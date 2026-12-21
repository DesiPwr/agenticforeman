// Package github opens and watches pull requests through the gh CLI, and
// pushes branches with git. afm never handles a GitHub token: gh finds its own
// login (or GH_TOKEN, if the operator set one for afm), and git uses the
// operator's own remote setup.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrNotFound is returned, wrapped, when a pull request number matches none.
var ErrNotFound = errors.New("not found")

// State is a pull request's state as GitHub reports it.
type State string

// The states gh reports.
const (
	Open   State = "OPEN"
	Merged State = "MERGED"
	Closed State = "CLOSED"
)

// Config names the repository as owner/name. It is passed on every call,
// because gh cannot always work it out from a remote (an SSH host alias, for
// example).
type Config struct {
	Repo string
	Bin  string           // default "gh"
	Env  []string         // default the process's own
	Now  func() time.Time // default time.Now; reads rate-limit resets
	// Timeout is the longest one gh call may take; default defaultTimeout.
	Timeout time.Duration
	// Meter counts the client's calls; default a meter of its own. A Pool
	// gives every client it makes the same one.
	Meter *Meter
	// Exec runs gh in place of the binary, as a test's fake GitHub does;
	// default the binary at Bin.
	Exec Exec
	// Reuse makes the client read less, as a server's shared clients do: an
	// answer read in the last sameRead is used again without asking, and
	// reads that only matter when a pull request changed are asked again
	// only once its head or updated time moves, or slowRefresh passes.
	Reuse bool
}

// Exec runs gh with args and stdin, and returns its stdout and stderr.
type Exec func(ctx context.Context, stdin string, args []string) (stdout, stderr string, err error)

// defaultTimeout bounds each gh call, so one that hangs fails rather than
// holding its caller, such as afm serve shutting down, for ever. It is
// under merge.Limit, so a hung merge call leaves time for the read-back.
const defaultTimeout = time.Minute

// Client runs gh for one repository. It remembers each REST response's ETag,
// so asking again costs nothing against the rate limit until it changes.
type Client struct {
	repo string
	bin  string
	env  []string
	now  func() time.Time
	// timeout bounds each gh call.
	timeout time.Duration
	meter   *Meter
	exec    Exec
	reuse   bool
	// noAllowEscapes is set once gh said it does not know
	// --allow-escape-sequences, a gh from before 2.106.
	noAllowEscapes atomic.Bool

	mu       sync.Mutex
	cache    map[string]cached // by REST path
	cacheMax int               // entries kept; see maxCached
	uses     uint64            // counts cache reads and writes, to find the least recent
	// stamps are each pull request's head commit and updated time as last
	// read, by number, and heads the same by head commit.
	stamps map[int]stamp
	heads  map[string]stamp
	// writes counts writes started and ended, and writing those under way,
	// so a read a write overlapped is not used again unasked.
	writes  uint64
	writing int
}

// maxCached bounds the ETag cache. Every new head commit adds check paths,
// so a long-running server would otherwise keep every commit it ever saw.
// A watched pull request needs about four entries.
const maxCached = 1024

// ErrNoDrafts is returned, wrapped, when the repo has no draft pull
// requests, as on a GitHub plan without them.
var ErrNoDrafts = errors.New("draft pull requests are not available in this repository")

// PR identifies a pull request. Draft is whether it is a draft.
type PR struct {
	Number int
	URL    string
	Draft  bool
	// Branch is the branch it is opened from, set when the caller that
	// opened or kept it knows it, as the conductor does for a worker's
	// build; "" otherwise.
	Branch string
}

// NewPR is a pull request to open, as a draft when Draft is set.
type NewPR struct {
	Base  string
	Head  string
	Title string
	Body  string
	Draft bool
}

// Status is where a pull request stands. MergeCommit is set once merged.
type Status struct {
	State       State
	MergeCommit string
	URL         string
}

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// New checks cfg and returns a client.
func New(cfg Config) (*Client, error) {
	if !repoPattern.MatchString(cfg.Repo) {
		return nil, fmt.Errorf("github: repository %q is not owner/name", cfg.Repo)
	}
	if cfg.Bin == "" {
		cfg.Bin = "gh"
	}
	if cfg.Env == nil {
		cfg.Env = os.Environ()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.Meter == nil {
		cfg.Meter = NewMeter(cfg.Now, nil)
	}
	return &Client{repo: cfg.Repo, bin: cfg.Bin, env: cfg.Env, now: cfg.Now, timeout: cfg.Timeout, meter: cfg.Meter, exec: cfg.Exec, reuse: cfg.Reuse,
		cache: map[string]cached{}, cacheMax: maxCached, stamps: map[int]stamp{}, heads: map[string]stamp{}}, nil
}

// Create opens a pull request and returns it. The body goes on stdin, so its
// length and content never meet the command line.
func (c *Client) Create(ctx context.Context, p NewPR) (PR, error) {
	args := []string{"pr", "create", "--repo", c.repo, "--base", p.Base, "--head", p.Head, "--title", p.Title, "--body-file", "-"}
	if p.Draft {
		args = append(args, "--draft")
	}
	out, err := c.gh(ctx, p.Body, args...)
	if err != nil {
		return PR{}, fmt.Errorf("open pull request for %s: %w", p.Head, noDrafts(err))
	}
	url := lastLine(out)
	n, err := numberFromURL(url)
	if err != nil {
		return PR{}, fmt.Errorf("open pull request for %s: %w", p.Head, err)
	}
	return PR{Number: n, URL: url, Draft: p.Draft}, nil
}

// MarkReady marks a draft pull request ready for review, which is when
// GitHub asks its code owners to review it.
func (c *Client) MarkReady(ctx context.Context, number int) error {
	if _, err := c.gh(ctx, "", "pr", "ready", strconv.Itoa(number), "--repo", c.repo); err != nil {
		return fmt.Errorf("mark pull request %d ready for review: %w", number, err)
	}
	return nil
}

// MarkDraft converts a pull request back to a draft, or returns an error
// wrapping ErrNoDrafts where the repo has none.
func (c *Client) MarkDraft(ctx context.Context, number int) error {
	if _, err := c.gh(ctx, "", "pr", "ready", strconv.Itoa(number), "--repo", c.repo, "--undo"); err != nil {
		return fmt.Errorf("convert pull request %d to a draft: %w", number, noDrafts(err))
	}
	return nil
}

// noDrafts wraps err in ErrNoDrafts when it is GitHub refusing a draft, as
// it does on a plan without them, so the caller can carry on without one.
func noDrafts(err error) error {
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "draft") && strings.Contains(msg, "not supported") {
		return fmt.Errorf("%w: %w", ErrNoDrafts, err)
	}
	return err
}

// FindOpen returns the open pull request from head, if there is one.
func (c *Client) FindOpen(ctx context.Context, head string) (PR, bool, error) {
	out, err := c.gh(ctx, "", "pr", "list", "--repo", c.repo, "--head", head, "--state", "open", "--json", "number,url,isDraft")
	if err != nil {
		return PR{}, false, fmt.Errorf("list pull requests for %s: %w", head, err)
	}
	var prs []struct {
		Number  int    `json:"number"`
		URL     string `json:"url"`
		IsDraft bool   `json:"isDraft"`
	}
	if err := json.Unmarshal([]byte(out), &prs); err != nil {
		return PR{}, false, fmt.Errorf("list pull requests for %s: decode: %w", head, err)
	}
	if len(prs) == 0 {
		return PR{}, false, nil
	}
	return PR{Number: prs[0].Number, URL: prs[0].URL, Draft: prs[0].IsDraft}, true, nil
}

// MergedPull is a merged pull request as a listing finds it. MergedBy is
// the login of whoever merged it, and MergedAt when. Base is the branch it
// merged into.
type MergedPull struct {
	Number      int
	URL         string
	Title       string
	Head        string
	Base        string
	MergeCommit string
	MergedBy    string
	MergedAt    time.Time
}

// FindMerged lists the newest merged pull requests from head, or, with no
// head, those a search for text finds, newest first.
func (c *Client) FindMerged(ctx context.Context, head, text string) ([]MergedPull, error) {
	args := []string{"pr", "list", "--repo", c.repo, "--state", "merged", "--limit", "20",
		"--json", "number,url,title,headRefName,baseRefName,mergeCommit,mergedBy,mergedAt"}
	what := "search " + text
	if head != "" {
		args, what = append(args, "--head", head), head
	} else {
		args = append(args, "--search", text)
	}
	out, err := c.gh(ctx, "", args...)
	if err != nil {
		return nil, fmt.Errorf("list merged pull requests for %s: %w", what, err)
	}
	var prs []struct {
		Number      int    `json:"number"`
		URL         string `json:"url"`
		Title       string `json:"title"`
		Head        string `json:"headRefName"`
		Base        string `json:"baseRefName"`
		MergeCommit *struct {
			OID string `json:"oid"`
		} `json:"mergeCommit"`
		MergedBy *struct {
			Login string `json:"login"`
		} `json:"mergedBy"`
		MergedAt *time.Time `json:"mergedAt"`
	}
	if err := json.Unmarshal([]byte(out), &prs); err != nil {
		return nil, fmt.Errorf("list merged pull requests for %s: decode: %w", what, err)
	}
	found := make([]MergedPull, 0, len(prs))
	for _, p := range prs {
		m := MergedPull{Number: p.Number, URL: p.URL, Title: p.Title, Head: p.Head, Base: p.Base}
		if p.MergeCommit != nil {
			m.MergeCommit = p.MergeCommit.OID
		}
		if p.MergedBy != nil {
			m.MergedBy = p.MergedBy.Login
		}
		if p.MergedAt != nil {
			m.MergedAt = p.MergedAt.UTC()
		}
		found = append(found, m)
	}
	return found, nil
}

// State reads a pull request's state, or returns an error wrapping
// ErrNotFound.
func (c *Client) State(ctx context.Context, number int) (Status, error) {
	n := strconv.Itoa(number)
	out, err := c.gh(ctx, "", "pr", "view", n, "--repo", c.repo, "--json", "state,mergeCommit,url")
	if err != nil {
		if strings.Contains(err.Error(), "Could not resolve to a PullRequest") {
			return Status{}, fmt.Errorf("pull request %d: %w", number, ErrNotFound)
		}
		return Status{}, fmt.Errorf("pull request %d: %w", number, err)
	}
	var v struct {
		State       State `json:"state"`
		MergeCommit *struct {
			OID string `json:"oid"`
		} `json:"mergeCommit"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return Status{}, fmt.Errorf("pull request %d: decode: %w", number, err)
	}
	st := Status{State: v.State, URL: v.URL}
	if v.MergeCommit != nil {
		st.MergeCommit = v.MergeCommit.OID
	}
	return st, nil
}

// Meter counts the client's calls.
func (c *Client) Meter() *Meter { return c.meter }

// gh runs one of gh's own commands. Its pr commands read and write through
// GraphQL; one that writes may change what the REST cache holds.
func (c *Client) gh(ctx context.Context, stdin string, args ...string) (string, error) {
	c.meter.record(APIGraphQL, "pr "+args[1], hitNone)
	if args[1] != "list" && args[1] != "view" {
		defer c.startWrite()()
	}
	stdout, stderr, err := c.run(ctx, stdin, args...)
	if err != nil {
		return "", fmt.Errorf("gh %s %s: %w: %s", args[0], args[1], err, stderr)
	}
	return strings.TrimSpace(stdout), nil
}

// waitDelay is how long a killed gh may keep its output open, through a
// child it started, before afm stops reading it.
const waitDelay = 5 * time.Second

// run runs gh with stdin, no longer than the client's timeout, and returns
// its stdout and trimmed stderr even when it fails.
func (c *Client) run(ctx context.Context, stdin string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	if c.exec != nil {
		return c.exec(ctx, stdin, args)
	}
	//nolint:gosec // G204: the configured gh with afm's own arguments.
	cmd := exec.CommandContext(ctx, c.bin, args...)
	// A fresh slice: appending to c.env could share its array between calls.
	cmd.Env = append(slices.Clone(c.env), "GH_PROMPT_DISABLED=1", "NO_COLOR=1")
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = waitDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("timed out after %s: %w", c.timeout, err)
	}
	return stdout.String(), strings.TrimSpace(stderr.String()), err
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

var prURL = regexp.MustCompile(`/pull/(\d+)$`)

func numberFromURL(url string) (int, error) {
	m := prURL.FindStringSubmatch(url)
	if m == nil {
		return 0, fmt.Errorf("gh printed %q, not a pull request URL", url)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, fmt.Errorf("pull request number in %q: %w", url, err)
	}
	return n, nil
}
