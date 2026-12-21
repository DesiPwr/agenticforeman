//go:build epic

package epicflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The test binary answers as gh when it runs under the name gh, with its
// state in $EPICFLOW_GH_DIR: the pull requests it opened, in state.json,
// and the bare repo each GitHub repo is, in repos.json. It is GitHub as afm
// sees it through gh: pull requests on the real bare remotes, one CI check
// that passes on every commit, and merges that really land on the base
// branch. One call at a time holds the state, as GitHub serialises writes.

const ghDirEnv = "EPICFLOW_GH_DIR"

type ghPR struct {
	Number   int    `json:"number"`
	Repo     string `json:"repo"`
	Head     string `json:"head"`
	Base     string `json:"base"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	State    string `json:"state"` // open, closed or merged
	Draft    bool   `json:"draft"`
	MergeSHA string `json:"merge_sha"`
	MergedAt string `json:"merged_at"`
	MergedBy string `json:"merged_by"`
}

type ghState struct {
	Next int    `json:"next"`
	PRs  []ghPR `json:"prs"`
}

// ghCall is one call afm made, kept in calls.jsonl so a failing test can
// show what afm asked.
type ghCall struct {
	Args []string `json:"args"`
	Out  string   `json:"out,omitempty"`
	Code int      `json:"code"`
}

type fakeGH struct {
	dir   string
	repos map[string]string // owner/name to its bare repo
	st    ghState
	out   strings.Builder
	errw  strings.Builder
}

func runFakeGH(args []string) int {
	dir := os.Getenv(ghDirEnv)
	if dir == "" {
		fmt.Fprintln(os.Stderr, "fake gh: no", ghDirEnv)
		return 2
	}
	holdRepoRead(dir, args)
	unlock, err := lockDir(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake gh:", err)
		return 2
	}
	defer unlock()
	g := &fakeGH{dir: dir}
	if err := readJSON(filepath.Join(dir, "repos.json"), &g.repos); err != nil {
		fmt.Fprintln(os.Stderr, "fake gh:", err)
		return 2
	}
	if err := readJSON(filepath.Join(dir, "state.json"), &g.st); err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(os.Stderr, "fake gh:", err)
		return 2
	}
	code := g.answer(args)
	if err := writeJSON(filepath.Join(dir, "state.json"), g.st); err != nil {
		fmt.Fprintln(os.Stderr, "fake gh:", err)
		return 2
	}
	appendLine(filepath.Join(dir, "calls.jsonl"), ghCall{Args: args, Out: trimOut(g.out.String() + g.errw.String()), Code: code})
	fmt.Fprint(os.Stdout, g.out.String())
	fmt.Fprint(os.Stderr, g.errw.String())
	return code
}

func trimOut(s string) string {
	if len(s) > 400 {
		return s[:400] + "..."
	}
	return s
}

// holdRepoRead holds a read of a repository (GET repos/owner/name), as a
// run's start makes, while dir holds a file named hold, after writing one
// named held: the test then knows the start is under way and when to let
// it go on.
func holdRepoRead(dir string, args []string) {
	if len(args) < 2 || args[0] != "api" || !repoPath.MatchString(args[len(args)-1]) ||
		slices.Contains(args, "PUT") || slices.Contains(args, "POST") {
		return
	}
	hold := filepath.Join(dir, "hold")
	if _, err := os.Stat(hold); err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, "held"), nil, 0o600)
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(hold); err != nil {
			return
		}
	}
}

// lockDir holds dir's lock file until the returned func runs.
func lockDir(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

func (g *fakeGH) answer(args []string) int {
	if len(args) == 0 {
		return g.fail(2, "fake gh: no command")
	}
	switch args[0] {
	case "--version":
		g.say("gh version 2.106.0 (epicflow fake)")
		return 0
	case "auth":
		g.say("github.com\n  Logged in to github.com account epicflow (fake)")
		return 0
	case "repo":
		return g.repoView(args)
	case "pr":
		return g.pr(args[1:])
	case "api":
		return g.api(args[1:])
	}
	return g.fail(2, "fake gh: unsupported "+strings.Join(args, " "))
}

func (g *fakeGH) say(s string) { g.out.WriteString(s + "\n") }

func (g *fakeGH) fail(code int, msg string) int {
	g.errw.WriteString(msg + "\n")
	return code
}

func (g *fakeGH) repoView(args []string) int {
	repo := "o/r"
	if len(args) > 2 {
		repo = args[2]
	}
	owner, name, _ := strings.Cut(repo, "/")
	b, _ := json.Marshal(map[string]any{"name": name, "nameWithOwner": repo, "owner": map[string]string{"login": owner},
		"url": "https://github.com/" + repo, "defaultBranchRef": map[string]string{"name": "main"}})
	g.say(string(b))
	return 0
}

// flag is the value after name in args, or "".
func flag(args []string, name string) string {
	if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func (g *fakeGH) find(repo string, number int) *ghPR {
	for i := range g.st.PRs {
		if g.st.PRs[i].Repo == repo && g.st.PRs[i].Number == number {
			return &g.st.PRs[i]
		}
	}
	return nil
}

func (g *fakeGH) pr(args []string) int {
	if len(args) == 0 {
		return g.fail(2, "fake gh: pr with no subcommand")
	}
	repo := flag(args, "--repo")
	switch args[0] {
	case "create":
		return g.create(repo, args)
	case "list":
		return g.list(repo, args)
	}
	if len(args) < 2 {
		return g.fail(2, "fake gh: pr "+args[0]+" with no number")
	}
	n, _ := strconv.Atoi(args[1])
	p := g.find(repo, n)
	if p == nil {
		return g.fail(1, fmt.Sprintf("GraphQL: Could not resolve to a PullRequest with the number of %d. (repository.pullRequest)", n))
	}
	switch args[0] {
	case "view":
		return g.view(p)
	case "ready":
		p.Draft = slices.Contains(args, "--undo")
		return 0
	case "edit":
		if t := flag(args, "--title"); t != "" {
			p.Title = t
		}
		if slices.Contains(args, "--body-file") {
			b, _ := io.ReadAll(os.Stdin)
			p.Body = string(b)
		}
		return 0
	}
	return g.fail(2, "fake gh: unsupported pr "+args[0])
}

func (g *fakeGH) create(repo string, args []string) int {
	body, _ := io.ReadAll(os.Stdin)
	head, base := flag(args, "--head"), flag(args, "--base")
	if _, err := g.git(repo, "rev-parse", "--verify", "refs/heads/"+head); err != nil {
		return g.fail(1, "pull request create failed: GraphQL: Head sha can't be blank, No commits between "+base+" and "+head)
	}
	g.st.Next++
	p := ghPR{Number: g.st.Next, Repo: repo, Head: head, Base: base, Title: flag(args, "--title"), Body: string(body),
		State: "open", Draft: slices.Contains(args, "--draft")}
	g.st.PRs = append(g.st.PRs, p)
	g.say(prURL(p))
	return 0
}

func prURL(p ghPR) string { return fmt.Sprintf("https://github.com/%s/pull/%d", p.Repo, p.Number) }

func (g *fakeGH) list(repo string, args []string) int {
	state, head := flag(args, "--state"), flag(args, "--head")
	out := []map[string]any{}
	for _, p := range g.st.PRs {
		if p.Repo != repo || (state != "" && state != "all" && p.State != state) || (head != "" && p.Head != head) {
			continue
		}
		if s := flag(args, "--search"); s != "" && !strings.Contains(p.Title+p.Body, s) {
			continue
		}
		out = append(out, map[string]any{"number": p.Number, "url": prURL(p), "isDraft": p.Draft, "title": p.Title,
			"headRefName": p.Head, "mergeCommit": mergeCommit(p), "mergedBy": map[string]string{"login": p.MergedBy},
			"mergedAt": p.MergedAt, "state": strings.ToUpper(p.State)})
	}
	b, _ := json.Marshal(out)
	g.say(string(b))
	return 0
}

func mergeCommit(p ghPR) any {
	if p.MergeSHA == "" {
		return nil
	}
	return map[string]string{"oid": p.MergeSHA}
}

func (g *fakeGH) view(p *ghPR) int {
	b, _ := json.Marshal(map[string]any{"state": strings.ToUpper(p.State), "mergeCommit": mergeCommit(*p), "url": prURL(*p)})
	g.say(string(b))
	return 0
}

// api answers gh api -i: a status line, headers, a blank line and the body.
func (g *fakeGH) api(args []string) int {
	method, path := "GET", ""
	fields := map[string]string{}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-i", "--allow-escape-sequences":
		case "-X":
			i++
			method = args[i]
		case "-H":
			i++
		case "-f", "-F":
			i++
			k, v, _ := strings.Cut(args[i], "=")
			fields[k] = v
		default:
			path = args[i]
		}
	}
	status, body := g.route(method, path, fields)
	g.say(fmt.Sprintf("HTTP/2.0 %d %s\nContent-Type: application/json\n", status, statusText(status)))
	g.say(body)
	if status >= 400 {
		fmt.Fprintf(&g.errw, "gh: %s (HTTP %d)\n", statusText(status), status)
		return 1
	}
	return 0
}

func statusText(code int) string {
	switch code {
	case 200:
		return "OK"
	case 201:
		return "Created"
	case 202:
		return "Accepted"
	case 404:
		return "Not Found"
	case 405:
		return "Method Not Allowed"
	case 409:
		return "Conflict"
	}
	return "Status"
}

var (
	pullPath   = regexp.MustCompile(`^repos/([^/]+/[^/]+)/pulls/(\d+)(/[a-z_-]+)?$`)
	issuePath  = regexp.MustCompile(`^repos/([^/]+/[^/]+)/issues/(\d+)/comments$`)
	commitPath = regexp.MustCompile(`^repos/([^/]+/[^/]+)/commits/([^/]+)/(check-runs|status)$`)
	branchPath = regexp.MustCompile(`^repos/([^/]+/[^/]+)/branches/(.+)$`)
	comparePth = regexp.MustCompile(`^repos/([^/]+/[^/]+)/compare/(.+)\.\.\.(.+)$`)
	repoPath   = regexp.MustCompile(`^repos/([^/]+/[^/]+)$`)
	runsPath   = regexp.MustCompile(`^repos/([^/]+/[^/]+)/actions/runs$`)
)

const notFound = `{"message":"Not Found"}`

func (g *fakeGH) route(method, raw string, fields map[string]string) (int, string) {
	path, query, _ := strings.Cut(raw, "?")
	q, _ := url.ParseQuery(query)
	if path == "graphql" {
		return 200, `{"data":{"repository":{"pullRequest":{"reviewDecision":null,"reviews":{"nodes":[]},"reviewThreads":{"nodes":[]}}}}}`
	}
	if m := pullPath.FindStringSubmatch(path); m != nil {
		n, _ := strconv.Atoi(m[2])
		return g.pull(method, m[1], n, m[3], q, fields)
	}
	if m := issuePath.FindStringSubmatch(path); m != nil {
		if method == "POST" {
			return 201, `{}`
		}
		return 200, `[]`
	}
	if m := commitPath.FindStringSubmatch(path); m != nil {
		return g.checks(m[3]), g.checksBody(m[3])
	}
	if runsPath.MatchString(path) {
		// Every commit's one check suite is a push's run, so afm counts it
		// on a base.
		return 200, `{"total_count":1,"workflow_runs":[{"id":1,"event":"push","check_suite_id":1}]}`
	}
	if m := branchPath.FindStringSubmatch(path); m != nil {
		sha, err := g.git(m[1], "rev-parse", "refs/heads/"+m[2])
		if err != nil {
			return 404, notFound
		}
		return 200, mustJSON(map[string]any{"name": m[2], "commit": map[string]string{"sha": sha}})
	}
	if m := comparePth.FindStringSubmatch(path); m != nil {
		return g.compare(m[1], m[2], m[3])
	}
	if m := repoPath.FindStringSubmatch(path); m != nil {
		return 200, mustJSON(map[string]any{"full_name": m[1], "allow_squash_merge": true, "allow_merge_commit": true,
			"allow_rebase_merge": true, "default_branch": "main"})
	}
	return 404, notFound
}

// checks is every commit's CI: one check, passed.
func (g *fakeGH) checks(string) int { return 200 }

func (g *fakeGH) checksBody(kind string) string {
	if kind == "status" {
		return `{"state":"success","statuses":[]}`
	}
	at := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	return mustJSON(map[string]any{"total_count": 1, "check_runs": []map[string]any{{
		"id": 1, "name": "test", "status": "completed", "conclusion": "success", "started_at": at, "completed_at": at,
		"app": map[string]string{"slug": "github-actions"}, "check_suite": map[string]int{"id": 1},
	}}})
}

// rev is a commit or a branch name as a revision git reads.
func (g *fakeGH) rev(repo, name string) string {
	if _, err := g.git(repo, "rev-parse", "--verify", "-q", "refs/heads/"+name); err == nil {
		return "refs/heads/" + name
	}
	return name
}

func (g *fakeGH) compare(repo, base, head string) (int, string) {
	base, head = g.rev(repo, base), g.rev(repo, head)
	behind, err := g.git(repo, "rev-list", "--count", head+".."+base)
	if err != nil {
		return 404, notFound
	}
	ahead, _ := g.git(repo, "rev-list", "--count", base+".."+head)
	b, _ := strconv.Atoi(behind)
	a, _ := strconv.Atoi(ahead)
	return 200, mustJSON(map[string]any{"behind_by": b, "ahead_by": a, "status": "diverged"})
}

func (g *fakeGH) pull(method, repo string, n int, sub string, q url.Values, fields map[string]string) (int, string) {
	p := g.find(repo, n)
	if p == nil {
		return 404, notFound
	}
	switch {
	case sub == "" && method == "GET":
		return 200, g.pullBody(p)
	case sub == "/merge" && method == "PUT":
		return g.merge(p, fields)
	case sub == "/update-branch" && method == "PUT":
		return g.updateBranch(p)
	case sub == "/files":
		if q.Get("page") != "" && q.Get("page") != "1" {
			return 200, `[]`
		}
		return 200, g.files(p)
	case sub == "/commits":
		return 200, g.commits(p)
	case sub == "/reviews", sub == "/comments":
		return 200, `[]`
	case sub == "/requested_reviewers":
		return 201, `{}`
	}
	return 404, notFound
}

func (g *fakeGH) pullBody(p *ghPR) string {
	head, _ := g.git(p.Repo, "rev-parse", "refs/heads/"+p.Head)
	return mustJSON(map[string]any{
		"number": p.Number, "state": map[bool]string{true: "closed", false: "open"}[p.State != "open"],
		"merged": p.State == "merged", "draft": p.Draft, "html_url": prURL(*p), "merge_commit_sha": p.MergeSHA,
		"title": p.Title, "body": p.Body, "mergeable_state": "clean", "mergeable": true,
		"updated_at": time.Now().UTC().Format(time.RFC3339Nano), "user": map[string]string{"login": "afm"},
		"head": map[string]string{"sha": head, "ref": p.Head}, "base": map[string]string{"ref": p.Base},
	})
}

func (g *fakeGH) files(p *ghPR) string {
	out, _ := g.git(p.Repo, "diff", "--name-only", "refs/heads/"+p.Base+"...refs/heads/"+p.Head)
	var fs []map[string]string
	for _, f := range strings.Fields(out) {
		fs = append(fs, map[string]string{"filename": f, "status": "modified"})
	}
	return mustJSON(fs)
}

func (g *fakeGH) commits(p *ghPR) string {
	out, _ := g.git(p.Repo, "log", "--format=%s", "refs/heads/"+p.Base+"..refs/heads/"+p.Head)
	var cs []map[string]any
	for _, s := range strings.Split(out, "\n") {
		if s != "" {
			cs = append(cs, map[string]any{"commit": map[string]string{"message": s}})
		}
	}
	return mustJSON(cs)
}

// merge lands p on its base in the bare repo, as GitHub's merge button
// does: a squash or merge commit pushed to the base branch.
func (g *fakeGH) merge(p *ghPR, fields map[string]string) (int, string) {
	if p.State != "open" || p.Draft {
		return 405, `{"message":"Pull Request is not mergeable"}`
	}
	head, _ := g.git(p.Repo, "rev-parse", "refs/heads/"+p.Head)
	if sha := fields["sha"]; sha != "" && sha != head {
		return 409, `{"message":"Head branch was modified. Review and try the merge again."}`
	}
	msg := cmpOr(fields["commit_title"], fmt.Sprintf("%s (#%d)", p.Title, p.Number))
	sha, err := g.land(p.Repo, p.Base, p.Head, msg, fields["merge_method"] != "merge")
	if err != nil {
		return 405, mustJSON(map[string]string{"message": "Merge conflict: " + err.Error()})
	}
	p.State, p.MergeSHA, p.MergedBy = "merged", sha, "epicflow"
	p.MergedAt = time.Now().UTC().Format(time.RFC3339)
	return 200, mustJSON(map[string]any{"sha": sha, "merged": true, "message": "Pull Request successfully merged"})
}

// updateBranch merges p's base into its head, as GitHub's Update branch
// does.
func (g *fakeGH) updateBranch(p *ghPR) (int, string) {
	if _, err := g.land(p.Repo, p.Head, p.Base, "Merge branch '"+p.Base+"' into "+p.Head, false); err != nil {
		return 409, mustJSON(map[string]string{"message": "merge conflict: " + err.Error()})
	}
	return 202, `{"message":"Updating pull request branch."}`
}

// land commits from onto into in repo's bare remote through a scratch
// clone and returns into's new tip.
func (g *fakeGH) land(repo, into, from, msg string, squash bool) (string, error) {
	tmp, err := os.MkdirTemp("", "epicflow-merge-")
	if err != nil {
		return "", fmt.Errorf("make a scratch clone: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	bare := g.repos[repo]
	steps := [][]string{{"clone", "-q", "-b", into, bare, tmp}}
	if squash {
		steps = append(steps, []string{"-C", tmp, "merge", "-q", "--squash", "origin/" + from},
			[]string{"-C", tmp, "commit", "-q", "--allow-empty", "-m", msg})
	} else {
		steps = append(steps, []string{"-C", tmp, "merge", "-q", "--no-ff", "-m", msg, "origin/" + from})
	}
	steps = append(steps, []string{"-C", tmp, "push", "-q", "origin", "HEAD:refs/heads/" + into})
	for _, s := range steps {
		if out, err := exec.CommandContext(context.Background(), "git", s...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(s, " "), err, out)
		}
	}
	return gitOut(tmp, "rev-parse", "HEAD")
}

func (g *fakeGH) git(repo string, args ...string) (string, error) {
	bare, ok := g.repos[repo]
	if !ok {
		return "", fmt.Errorf("no repo %s", repo)
	}
	return gitOut("", append([]string{"--git-dir", bare}, args...)...)
}

func gitOut(dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, ee.Stderr)
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	if string(b) == "null" {
		return "[]"
	}
	return string(b)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

// writeJSON replaces path with v in one step, so a reader never sees half.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func appendLine(path string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
	_ = f.Close()
}
