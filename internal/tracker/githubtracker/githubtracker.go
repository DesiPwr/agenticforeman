// Package githubtracker is a tracker.Tracker over one repository's GitHub
// issues, called through the operator's own gh CLI, so afm never reads a
// token. Ticket AFM-42 is issue #42 of the configured repository, under
// the configured key prefix; pull requests are never tickets.
//
// GitHub issues are only open or closed, so a status is a label: an open
// issue in "In Progress" carries the label "status: In Progress". The done
// status closes the issue as completed, a closed status closes it as not
// planned, and every write is read back before it returns nil.
package githubtracker

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// API is GitHub's REST API as the tracker calls it: one request on path,
// with in as its JSON body (nil for none), and the answer decoded into out
// (nil to drop it). A 404 wraps github.ErrNotFound. *github.Client is one,
// running the operator's gh.
type API interface {
	Call(ctx context.Context, method, path string, in, out any) error
}

// Config is the repository and workflow the tracker keeps.
type Config struct {
	// Repo is where the issues live, as owner/name.
	Repo string
	// Prefix starts every ticket key, as AFM in AFM-42.
	Prefix string
	// Statuses are the statuses an open issue can be in, each a label
	// StatusLabel names, in the order tickets move through them.
	Statuses []string
	// Done is the status that closes an issue as completed.
	Done string
	// Closed are statuses that close an issue as not planned: a blocker in
	// one never merges, so it holds nobody.
	Closed []string
}

// StatusLabelPrefix starts every label that is a status.
const StatusLabelPrefix = "status: "

// StatusLabel is the label an open issue in status carries.
func StatusLabel(status string) string { return StatusLabelPrefix + status }

// closedFallback is the status a closed, not planned issue reads as when
// the workflow names no closed status: tracker.Closed knows it.
const closedFallback = "Closed"

// Tracker is one repository's issues.
type Tracker struct {
	api API
	cfg Config
	key *regexp.Regexp

	mu sync.Mutex
	// labels are the label names the repository is known to have, read
	// once and kept, as afm only ever adds labels.
	labels map[string]bool
	// operator is the gh login afm runs as, read once.
	operator string
}

var (
	repoShape   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	prefixShape = regexp.MustCompile(`^[A-Z][A-Z0-9]*$`)
)

// New returns the tracker for cfg's repository, calling GitHub through api.
func New(api API, cfg Config) (*Tracker, error) {
	switch {
	case !repoShape.MatchString(cfg.Repo):
		return nil, fmt.Errorf("github tracker: repo %q is not owner/name", cfg.Repo)
	case !prefixShape.MatchString(cfg.Prefix):
		return nil, fmt.Errorf("github tracker: prefix %q must be capital letters and digits, starting with a letter", cfg.Prefix)
	case !oneLine(cfg.Done):
		return nil, errors.New("github tracker: no done status")
	}
	for _, s := range slices.Concat(cfg.Statuses, cfg.Closed) {
		if !oneLine(s) {
			return nil, fmt.Errorf("github tracker: status %q must be one non-blank line", s)
		}
	}
	return &Tracker{
		api: api, cfg: cfg,
		key: regexp.MustCompile(`^` + cfg.Prefix + `-([1-9][0-9]{0,9})$`),
	}, nil
}

func oneLine(s string) bool { return strings.TrimSpace(s) != "" && !strings.ContainsAny(s, "\r\n") }

// Key is the ticket key of issue number n.
func (t *Tracker) Key(n int) string { return t.cfg.Prefix + "-" + strconv.Itoa(n) }

// Number is the issue number key names. A key with another prefix, or
// not a number, matches no ticket.
func (t *Tracker) Number(key string) (int, error) {
	m := t.key.FindStringSubmatch(key)
	if m == nil {
		return 0, fmt.Errorf("ticket %s is not a %s-<issue number> key of %s: %w", key, t.cfg.Prefix, t.cfg.Repo, tracker.ErrNotFound)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, fmt.Errorf("ticket %s: %w", key, tracker.ErrNotFound)
	}
	return n, nil
}

func (t *Tracker) path(format string, args ...any) string {
	return "repos/" + t.cfg.Repo + "/" + fmt.Sprintf(format, args...)
}

func (t *Tracker) checkTeam(team string) error {
	if team != "" && team != t.cfg.Prefix {
		return fmt.Errorf("team %q is not this tracker's key prefix %q: %w", team, t.cfg.Prefix, tracker.ErrNotFound)
	}
	return nil
}

// Ping reads the repository itself: one call, whatever its issues, that
// proves GitHub answers and shows it the repository. Statuses cannot, as
// they are the tracker's own settings.
func (t *Tracker) Ping(ctx context.Context) error {
	if err := t.api.Call(ctx, "GET", "repos/"+t.cfg.Repo, nil, nil); err != nil {
		return fmt.Errorf("read repository %s: %w", t.cfg.Repo, err)
	}
	return nil
}

// Statuses lists the open statuses, then done, then the closed ones. A
// repository holds one team's tickets, its key prefix, so any other team
// is unknown.
func (t *Tracker) Statuses(_ context.Context, team string) ([]string, error) {
	if err := t.checkTeam(team); err != nil {
		return nil, fmt.Errorf("list statuses: %w", err)
	}
	return t.cfg.names(), nil
}

// names are the workflow's statuses, each once: open ones, done, closed.
func (c Config) names() []string {
	var out []string
	for _, s := range slices.Concat(c.Statuses, []string{c.Done}, c.Closed) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// closes reports whether status closes an issue, and with which reason.
func (t *Tracker) closes(status string) (string, bool) {
	switch {
	case status == t.cfg.Done:
		return "completed", true
	case slices.Contains(t.cfg.Closed, status):
		return "not_planned", true
	}
	return "", false
}
