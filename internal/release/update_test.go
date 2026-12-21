package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as a fake gh when FAKE_GH_DIR is set: `run list
// --commit <sha>` prints $FAKE_GH_DIR/runs-<sha>.json, or [] if there is none.
// Like gh, --branch and --event keep only the runs whose headBranch and event
// match. A file named hang makes it sleep for a minute first. A file named
// refuse makes run list fail as GitHub does for a login that cannot read the
// repo, unless GH_TOKEN holds the file's content; `auth token -u <user>`
// prints $FAKE_GH_DIR/token-<user>, failing when there is none.
func TestMain(m *testing.M) {
	if dir := os.Getenv("FAKE_GH_DIR"); dir != "" {
		os.Exit(fakeGH(dir))
	}
	os.Exit(m.Run())
}

func fakeGH(dir string) int {
	args := os.Args[1:]
	_ = os.WriteFile(filepath.Join(dir, "called"), []byte(strings.Join(args, " ")), 0o600)
	if _, err := os.Stat(filepath.Join(dir, "hang")); err == nil {
		// Hangs until the test's timeout kills it; nothing waits on the
		// minute running out.
		time.Sleep(time.Minute)
	}
	if code, done := fakeLogin(dir, args); done {
		return code
	}
	flags := map[string]string{}
	for i := 0; i+1 < len(args); i++ {
		if strings.HasPrefix(args[i], "--") {
			flags[args[i]] = args[i+1]
		}
	}
	commit, ok := flags["--commit"]
	if !ok {
		fmt.Fprintln(os.Stderr, "fake gh: unsupported", args)
		return 2
	}
	b, err := os.ReadFile(filepath.Join(dir, "runs-"+commit+".json"))
	if err != nil {
		fmt.Println("[]")
		return 0
	}
	var runs []map[string]any
	if err := json.Unmarshal(b, &runs); err != nil {
		fmt.Print(string(b)) // malformed on purpose: the caller reports it
		return 0
	}
	kept := []map[string]any{}
	for _, r := range runs {
		if branch, ok := flags["--branch"]; ok && r["headBranch"] != branch {
			continue
		}
		if event, ok := flags["--event"]; ok && r["event"] != event {
			continue
		}
		kept = append(kept, r)
	}
	out, _ := json.Marshal(kept)
	fmt.Print(string(out))
	return 0
}

// fakeLogin answers gh auth token -u <user> with the user's token, and
// refuses any other call whose login GitHub would refuse: there is a refuse
// file and GH_TOKEN is not the token it names. done is false when the call
// goes on to run list.
func fakeLogin(dir string, args []string) (code int, done bool) {
	if len(args) == 4 && args[0] == "auth" && args[1] == "token" && args[2] == "-u" {
		b, err := os.ReadFile(filepath.Join(dir, "token-"+args[3]))
		if err != nil {
			fmt.Fprintf(os.Stderr, "no oauth token found for github.com account %s\n", args[3])
			return 1, true
		}
		fmt.Print(string(b))
		return 0, true
	}
	if want, err := os.ReadFile(filepath.Join(dir, "refuse")); err == nil && os.Getenv("GH_TOKEN") != string(want) {
		fmt.Fprintln(os.Stderr, "GraphQL: Could not resolve to a Repository with the name 'o/r'. (repository)")
		return 1, true
	}
	return 0, false
}

func mustBeAbs(t *testing.T, dir string) {
	t.Helper()
	if !filepath.IsAbs(dir) {
		t.Fatalf("refusing to use %q: not an absolute path", dir)
	}
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	mustBeAbs(t, dir)
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	mustBeAbs(t, dir)
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The fixture embeds internal/webui/dist as afm does, and its version line
// says whether the build put an index.html there.
const fixtureMain = `package main

import (
	"fmt"
	"runtime/debug"

	"example.com/afmfixture/internal/webui"
)

func main() {
	info, _ := debug.ReadBuildInfo()
	fmt.Println("afm " + info.Main.Version)
	if webui.Built() {
		fmt.Println("web UI: built in")
	} else {
		fmt.Println("web UI: not built in")
	}
}
`

const fixtureWebUI = `package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

func Built() bool {
	_, err := fs.Stat(dist, "dist/index.html")
	return err == nil
}
`

// fakeWeb stands in for the npm build: Build writes index (when it is not
// nil) as the clone's internal/webui/dist/index.html.
type fakeWeb struct {
	missing error
	index   *string
	built   bool
}

func (w *fakeWeb) Ready() error { return w.missing }

func (w *fakeWeb) Build(_ context.Context, src string) error {
	w.built = true
	if w.index == nil {
		return nil
	}
	if err := os.WriteFile(filepath.Join(src, "internal", "webui", "dist", "index.html"), []byte(*w.index), 0o600); err != nil {
		return fmt.Errorf("fake web build: %w", err)
	}
	return nil
}

func page(s string) *string { return &s }

type fixture struct {
	operator string
	tags     map[string]string // tag -> commit
	install  string
	ghDir    string
}

// newFixture makes a remote holding a tiny afm-like program tagged v0.1.0 and
// v0.2.0, and the operator's clone of it with neither tag fetched yet.
func newFixture(t *testing.T) fixture {
	t.Helper()
	base := t.TempDir()
	author := filepath.Join(base, "author")
	remote := filepath.Join(base, "remote.git")
	gitT(t, base, "init", "-q", "--bare", "-b", "main", remote)
	gitT(t, base, "clone", "-q", remote, author)
	write(t, author, "go.mod", "module example.com/afmfixture\n\ngo 1.25\n")
	write(t, author, "cmd/afm/main.go", fixtureMain)
	write(t, author, "internal/webui/webui.go", fixtureWebUI)
	write(t, author, "internal/webui/dist/.gitkeep", "")
	// As afm's own: the web build is ignored, so it does not make the clone
	// dirty and the binary still reports the plain tag.
	write(t, author, ".gitignore", "/web/node_modules/\n/internal/webui/dist/*\n!/internal/webui/dist/.gitkeep\n")
	gitT(t, author, "add", ".")
	gitT(t, author, "commit", "-q", "-m", "one")
	gitT(t, author, "push", "-q", "origin", "main")
	operator := filepath.Join(base, "operator")
	gitT(t, base, "clone", "-q", "--no-tags", remote, operator)

	tags := map[string]string{}
	for _, tag := range []string{"v0.1.0", "v0.2.0"} {
		write(t, author, "notes.txt", tag+"\n")
		gitT(t, author, "add", ".")
		gitT(t, author, "commit", "-q", "-m", tag)
		gitT(t, author, "tag", tag)
		tags[tag] = gitT(t, author, "rev-parse", "HEAD")
	}
	gitT(t, author, "push", "-q", "--tags", "origin", "main")
	return fixture{operator: operator, tags: tags, install: filepath.Join(base, "bin", "afm"), ghDir: t.TempDir()}
}

// updater installs with a web build that makes an index.html.
func (f fixture) updater(t *testing.T) *Updater {
	t.Helper()
	return f.updaterWith(t, &fakeWeb{index: page("<html>afm</html>")}, false)
}

func (f fixture) updaterWith(t *testing.T, web WebBuilder, noUI bool) *Updater {
	t.Helper()
	u, err := NewUpdater(UpdaterConfig{
		Repo: f.operator, Remote: "origin", GitHubRepo: "o/r", InstallPath: f.install,
		GHBin: os.Args[0], Env: append(os.Environ(), "FAKE_GH_DIR="+f.ghDir),
		Web: web, NoUI: noUI,
	})
	if err != nil {
		t.Fatalf("NewUpdater: %v", err)
	}
	return u
}

// ci sets the CI runs GitHub reports for v0.2.0, the newest tag.
func (f fixture) ci(t *testing.T, runs string) {
	t.Helper()
	write(t, f.ghDir, "runs-"+f.tags["v0.2.0"]+".json", runs)
}

const passed = `[{"status":"completed","conclusion":"success","workflowName":"ci"}]`

// mainPassed is the green run from the push to main, the only run a release
// commit gets.
const mainPassed = `[{"status":"completed","conclusion":"success","workflowName":"ci","event":"push","headBranch":"main"}]`

func installedVersion(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), path).CombinedOutput()
	if err != nil {
		t.Fatalf("run installed afm: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestUpdateInstallsTheLatestTagWhenCIPassed(t *testing.T) {
	f := newFixture(t)
	f.ci(t, passed)
	before := gitT(t, f.operator, "status", "--porcelain")

	out, err := f.updater(t).Update(context.Background(), "v0.1.0")
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if !out.Installed || !out.UI || out.From != "v0.1.0" || out.To != "v0.2.0" || out.Path != f.install {
		t.Errorf("outcome = %+v", out)
	}
	// go build stamps the tag, and embeds the web build made before it.
	if got := installedVersion(t, f.install); got != "afm v0.2.0\nweb UI: built in" {
		t.Errorf("installed binary says %q, want afm v0.2.0", got)
	}
	if got := gitT(t, f.operator, "status", "--porcelain"); got != before {
		t.Errorf("operator's checkout changed: %q", got)
	}
	if list := gitT(t, f.operator, "worktree", "list"); strings.Count(list, "\n") != 0 {
		t.Errorf("a build worktree was left behind:\n%s", list)
	}
}

// CI runs on main, not on tags: a tag reuses the run its commit got when it
// was pushed to main.
func TestUpdateAcceptsATagWhoseOnlyRunIsMains(t *testing.T) {
	f := newFixture(t)
	f.ci(t, mainPassed)

	out, err := f.updater(t).Update(context.Background(), "v0.1.0")
	if err != nil || !out.Installed || out.To != "v0.2.0" {
		t.Fatalf("Update with main's run on the tag's commit = %+v, %v", out, err)
	}
	if got := installedVersion(t, f.install); !strings.HasPrefix(got, "afm v0.2.0\n") {
		t.Errorf("installed binary says %q", got)
	}
}

func TestUpdateWithARelativeRepo(t *testing.T) {
	f := newFixture(t)
	f.ci(t, passed)
	t.Chdir(f.operator) // as `afm self-update` runs, with the default --repo "."
	u, err := NewUpdater(UpdaterConfig{
		Repo: ".", Remote: "origin", GitHubRepo: "o/r", InstallPath: f.install,
		GHBin: os.Args[0], Env: append(os.Environ(), "FAKE_GH_DIR="+f.ghDir), Web: &fakeWeb{index: page("<html>")},
	})
	if err != nil {
		t.Fatalf("NewUpdater: %v", err)
	}
	out, err := u.Update(context.Background(), "devel")
	if err != nil || !out.Installed {
		t.Fatalf("Update with --repo . = %+v, %v", out, err)
	}
	if got := installedVersion(t, f.install); !strings.HasPrefix(got, "afm v0.2.0\n") {
		t.Errorf("installed binary says %q", got)
	}
}

// A gh that never answers fails the CI check at its timeout.
func TestCIPassedTimesOut(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "hang", "")
	u, err := NewUpdater(UpdaterConfig{
		Repo: dir, Remote: "origin", GitHubRepo: "o/r", InstallPath: filepath.Join(dir, "afm"),
		GHBin: os.Args[0], Env: append(os.Environ(), "FAKE_GH_DIR="+dir), GHTimeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = u.ciPassed(context.Background(), u.cfg.Env, "abc")
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("ciPassed took %s with a 200ms timeout", took)
	}
	if err == nil || !strings.Contains(err.Error(), "timed out after 200ms") {
		t.Fatalf("ciPassed = %v, want a timeout error", err)
	}
}

func TestUpdateRefusesWithoutPassingCI(t *testing.T) {
	tests := map[string]string{
		"no CI run": "",
		"CI failed": `[{"status":"completed","conclusion":"failure","workflowName":"ci"}]`,
		"main's run failed": `[{"status":"completed","conclusion":"failure","workflowName":"ci",` +
			`"event":"push","headBranch":"main"}]`,
		"CI running": `[{"status":"in_progress","conclusion":"","workflowName":"ci"}]`,
		"one of two failed": `[{"status":"completed","conclusion":"success","workflowName":"ci"},` +
			`{"status":"completed","conclusion":"failure","workflowName":"ci"}]`,
	}
	for name, runs := range tests {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if runs != "" {
				f.ci(t, runs)
			}
			write(t, filepath.Dir(f.install), "afm", "old binary")

			out, err := f.updater(t).Update(context.Background(), "v0.1.0")
			if !errors.Is(err, ErrCINotPassed) {
				t.Fatalf("err = %v, want ErrCINotPassed", err)
			}
			if out.Installed {
				t.Error("outcome says installed")
			}
			if b, _ := os.ReadFile(f.install); string(b) != "old binary" {
				t.Error("the installed binary was replaced without passing CI")
			}
		})
	}
}

func TestUpdateWhenAlreadyLatest(t *testing.T) {
	f := newFixture(t)
	out, err := f.updater(t).Update(context.Background(), "v0.2.0")
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if out.Installed || out.To != "v0.2.0" {
		t.Errorf("outcome = %+v, want nothing installed", out)
	}
	if _, err := os.Stat(filepath.Join(f.ghDir, "called")); err == nil {
		t.Error("asked GitHub about CI with nothing to install")
	}
}

func TestUpdateFromADevBuild(t *testing.T) {
	f := newFixture(t)
	f.ci(t, passed)
	out, err := f.updater(t).Update(context.Background(), "v0.0.0-20261126043912-33cb741d8fd9+dirty")
	if err != nil || !out.Installed || out.To != "v0.2.0" {
		t.Errorf("Update from a dev build = %+v, %v", out, err)
	}
}

func TestUpdateWithNoTags(t *testing.T) {
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	operator := filepath.Join(base, "operator")
	gitT(t, base, "init", "-q", "--bare", "-b", "main", remote)
	gitT(t, base, "clone", "-q", remote, operator)
	write(t, operator, "a.txt", "x")
	gitT(t, operator, "add", ".")
	gitT(t, operator, "commit", "-q", "-m", "x")
	gitT(t, operator, "push", "-q", "origin", "main")
	u, err := NewUpdater(UpdaterConfig{Repo: operator, Remote: "origin", GitHubRepo: "o/r", InstallPath: filepath.Join(base, "afm")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Update(context.Background(), "devel"); err == nil || !strings.Contains(err.Error(), "no release tags") {
		t.Errorf("err = %v, want no release tags", err)
	}
}

func TestNewUpdaterValidates(t *testing.T) {
	for name, cfg := range map[string]UpdaterConfig{
		"no repo":         {Remote: "origin", GitHubRepo: "o/r", InstallPath: "/x"},
		"no remote":       {Repo: "/r", GitHubRepo: "o/r", InstallPath: "/x"},
		"no github repo":  {Repo: "/r", Remote: "origin", InstallPath: "/x"},
		"relative target": {Repo: "/r", Remote: "origin", GitHubRepo: "o/r", InstallPath: "bin/afm"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewUpdater(cfg); err == nil {
				t.Error("NewUpdater succeeded, want an error")
			}
		})
	}
}

// Without Node, nothing is built or installed, and the error says what to
// install. With NoUI (--no-ui) the same update installs a binary without the UI.
func TestUpdateWithoutNode(t *testing.T) {
	missing := fmt.Errorf("npm not found: %w", ErrWebToolsMissing)

	f := newFixture(t)
	f.ci(t, passed)
	write(t, filepath.Dir(f.install), "afm", "old binary")
	web := &fakeWeb{missing: missing}
	out, err := f.updaterWith(t, web, false).Update(context.Background(), "v0.1.0")
	if !errors.Is(err, ErrWebToolsMissing) || !strings.Contains(err.Error(), "install Node.js") || !strings.Contains(err.Error(), "--no-ui") {
		t.Fatalf("err = %v, want one saying to install Node.js or use --no-ui", err)
	}
	if out.Installed || web.built {
		t.Errorf("outcome = %+v, built = %v; want nothing built", out, web.built)
	}
	if b, _ := os.ReadFile(f.install); string(b) != "old binary" {
		t.Error("the installed binary was replaced without Node")
	}

	web = &fakeWeb{missing: missing}
	out, err = f.updaterWith(t, web, true).Update(context.Background(), "v0.1.0")
	if err != nil || !out.Installed || out.UI {
		t.Fatalf("Update with NoUI = %+v, %v; want installed without the UI", out, err)
	}
	if web.built {
		t.Error("NoUI ran the web build")
	}
	if got := installedVersion(t, f.install); got != "afm v0.2.0\nweb UI: not built in" {
		t.Errorf("installed binary says %q", got)
	}
}

// A web build that leaves no index.html, or an empty one, stops the install.
func TestUpdateRefusesAnEmptyWebBuild(t *testing.T) {
	for name, index := range map[string]*string{"missing": nil, "empty": page("")} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.ci(t, passed)
			write(t, filepath.Dir(f.install), "afm", "old binary")
			out, err := f.updaterWith(t, &fakeWeb{index: index}, false).Update(context.Background(), "v0.1.0")
			if err == nil || !strings.Contains(err.Error(), "index.html") {
				t.Fatalf("err = %v, want one naming index.html", err)
			}
			if out.Installed {
				t.Error("outcome says installed")
			}
			if b, _ := os.ReadFile(f.install); string(b) != "old binary" {
				t.Error("the installed binary was replaced by one without the UI")
			}
		})
	}
}

// A build whose binary does not report the UI it was given is refused.
func TestCheckVersionWantsTheUI(t *testing.T) {
	dir := t.TempDir()
	bin := script(t, dir, "afm", "echo afm v1.0.0\necho 'web UI: not built in'\n")
	if err := checkVersion(context.Background(), bin, "v1.0.0", false); err != nil {
		t.Errorf("checkVersion without the UI = %v", err)
	}
	if err := checkVersion(context.Background(), bin, "v1.0.0", true); err == nil || !strings.Contains(err.Error(), "UI") {
		t.Errorf("checkVersion wanting the UI = %v, want an error", err)
	}
	if err := checkVersion(context.Background(), bin, "v2.0.0", false); err == nil {
		t.Error("checkVersion accepted the wrong tag")
	}
}
