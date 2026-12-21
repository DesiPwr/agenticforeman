//go:build epic

package epicflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/app"
	"github.com/DesiPwr/agenticforeman/internal/cli"
)

// TestMain lets the test binary stand in for claude and gh, under those
// names, on the server's PATH.
func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "claude":
		os.Exit(runFakeClaude(os.Args[1:]))
	case "gh":
		os.Exit(runFakeGH(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// flowLimit bounds the whole flow, inside make test-epic's five minutes.
const flowLimit = 4 * time.Minute

// world is everything the server works on, in one temporary directory.
type world struct {
	root      string
	pack      string
	apiClone  string
	webClone  string
	remotes   map[string]string // owner/name to bare repo
	ghDir     string
	claudeDir string
	url       string
	token     string
	http      *http.Client
}

func newWorld(t *testing.T) *world {
	t.Helper()
	dir := t.TempDir()
	// EPICFLOW_KEEP keeps the world after the test, to read what afm and
	// the fakes did.
	if os.Getenv("EPICFLOW_KEEP") != "" {
		var err error
		if dir, err = os.MkdirTemp("", "epicflow-"); err != nil {
			t.Fatal(err)
		}
		t.Logf("the world is kept in %s", dir)
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := &world{root: root, pack: filepath.Join(root, "pack"), ghDir: filepath.Join(root, "gh"),
		claudeDir: filepath.Join(root, "claude"), remotes: map[string]string{}, http: &http.Client{}}
	home := filepath.Join(root, "home")
	for _, d := range []string{home, w.ghDir, w.claudeDir, filepath.Join(root, "bin")} {
		mkdir(t, d)
	}
	w.environment(t, home)
	w.apiClone = w.repo(t, apiRepo, apiBase, map[string]string{"docs/orders.md": requirements})
	w.webClone = w.repo(t, webRepo, webBase, nil)
	if err := writeJSON(filepath.Join(w.ghDir, "repos.json"), w.remotes); err != nil {
		t.Fatal(err)
	}
	w.writePack(t)
	return w
}

// environment points the server, git and the fakes at the world: the test
// binary as claude and gh first on PATH, and a home of its own, so nothing
// reaches the operator's ~/.afm, ~/.claude or git config.
func (w *world) environment(t *testing.T, home string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude", "gh"} {
		if err := os.Symlink(self, filepath.Join(w.root, "bin", name)); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(home, ".gitconfig"), "[user]\n\tname = epicflow\n\temail = epicflow@example.com\n"+
		"[init]\n\tdefaultBranch = main\n[advice]\n\tdetachedHead = false\n")
	for k, v := range map[string]string{
		"HOME": home, "PATH": filepath.Join(w.root, "bin") + string(os.PathListSeparator) + os.Getenv("PATH"),
		ghDirEnv: w.ghDir, claudeDirEnv: w.claudeDir, "GIT_CONFIG_NOSYSTEM": "1", "CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude"),
		// A race-enabled fake sleeps a second at exit unless told not to.
		"GORACE": "atexit_sleep_ms=0", "LINEAR_API_KEY": "", "GH_TOKEN": "", "GITHUB_TOKEN": "",
	} {
		t.Setenv(k, v)
	}
}

// repo makes name's bare remote, whose path ends in owner/name.git as
// GitHub's do, with base branched from main, and the operator's clone of it.
func (w *world) repo(t *testing.T, name, base string, files map[string]string) string {
	t.Helper()
	bare := filepath.Join(w.root, "remotes", name+".git")
	seed := filepath.Join(w.root, "seed", name)
	clone := filepath.Join(w.root, "src", filepath.Base(name))
	mkdir(t, bare)
	git(t, bare, "init", "-q", "--bare", "-b", "main")
	git(t, w.root, "clone", "-q", bare, seed)
	writeFile(t, filepath.Join(seed, "README.md"), "# "+name+"\n")
	for f, body := range files {
		writeFile(t, filepath.Join(seed, f), body)
	}
	git(t, seed, "add", ".")
	git(t, seed, "commit", "-q", "-m", "chore: start "+name)
	git(t, seed, "push", "-q", "origin", "HEAD:refs/heads/main")
	if base != "main" {
		git(t, seed, "checkout", "-q", "-b", base)
		writeFile(t, filepath.Join(seed, "BRANCH.md"), "The "+base+" branch.\n")
		git(t, seed, "add", ".")
		git(t, seed, "commit", "-q", "-m", "chore: start "+base)
		git(t, seed, "push", "-q", "origin", "HEAD:refs/heads/"+base)
	}
	git(t, w.root, "clone", "-q", bare, clone)
	w.remotes[name] = bare
	return clone
}

// writePack writes the pack: a file tracker, and the drafting skill as one
// of its plugins.
func (w *world) writePack(t *testing.T) {
	t.Helper()
	mkdir(t, filepath.Join(w.pack, "tickets"))
	writeFile(t, filepath.Join(w.pack, "pack.toml"), `[tracker]
kind = "file"
team = "T"
prefix = "T"
dir = "tickets"

[intake]
draft = "`+draftSkill+`"

[crew]
builder_min = 6
builder_max = 12
qa_min = 2
qa_max = 4
reviewer_min = 2
reviewer_max = 4
max_agents = 40
`)
	plugin := filepath.Join(w.pack, "plugins", "epicflow")
	writeFile(t, filepath.Join(plugin, ".claude-plugin", "plugin.json"), `{"name": "epicflow"}`+"\n")
	writeFile(t, filepath.Join(plugin, "skills", "ticket-drafter", "SKILL.md"),
		"---\nname: ticket-drafter\ndescription: Drafts an epic's tickets.\n---\nDraft each ticket whole.\n")
}

// serve starts the real afm server on the world and waits until it
// answers. It runs as a tagged release, as afm only builds from one.
func (w *world) serve(ctx context.Context, t *testing.T) <-chan error {
	t.Helper()
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	tokenFile := filepath.Join(w.root, "api.token")
	done := make(chan error, 1)
	go func() {
		done <- app.Serve(ctx, cli.ServeOptions{Addr: addr, Store: filepath.Join(w.root, "afm", "afm.db"),
			TokenFile: tokenFile, Pack: w.pack, Version: "v0.1.999"})
	}()
	w.url = "http://" + addr
	deadline := time.Now().Add(30 * time.Second)
	for {
		select {
		case err := <-done:
			t.Fatalf("afm serve exited: %v", err)
		default:
		}
		if b, err := os.ReadFile(tokenFile); err == nil {
			w.token = strings.TrimSpace(string(b))
			if w.call(ctx, http.MethodGet, "/server", nil, nil) == nil {
				return done
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("afm serve did not answer within 30s")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// send sends one API call with the server's token and returns its
// response, whose body the caller closes.
func (w *world) send(ctx context.Context, method, path string, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, fmt.Errorf("%s %s: encode: %w", method, path, err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, w.url+path, body)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	req.Header.Set("Authorization", "Bearer "+w.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	return resp, nil
}

// call sends one API call and decodes its answer into out, when given.
func (w *world) call(ctx context.Context, method, path string, in, out any) error {
	resp, err := w.send(ctx, method, path, in)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%s %s: read: %w", method, path, err)
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return fmt.Errorf("%s %s: decode %s: %w", method, path, b, err)
		}
	}
	return nil
}

// hangUpOnce sends a request and gives up on it once the server is at
// work on it, as a browser that navigates away does: GitHub holds the
// run start's read of a repo until the request's context has ended, so
// the server goes on with the request gone. It returns how the request
// ended, which is the client's own cancellation unless the server
// answered first.
func (w *world) hangUpOnce(ctx context.Context, t *testing.T, path string, in any) error {
	t.Helper()
	hold, held := filepath.Join(w.ghDir, "hold"), filepath.Join(w.ghDir, "held")
	writeFile(t, hold, "")
	defer func() { _ = os.Remove(hold) }()
	reqCtx, hangUp := context.WithCancel(ctx)
	defer hangUp()
	ended := make(chan error, 1)
	go func() {
		resp, err := w.send(reqCtx, http.MethodPost, path, in)
		if err == nil {
			_ = resp.Body.Close()
			err = fmt.Errorf("%s answered %d before the request was given up", path, resp.StatusCode)
		}
		ended <- err
	}()
	for {
		if _, err := os.Stat(held); err == nil {
			break
		}
		select {
		case err := <-ended:
			return err
		case <-ctx.Done():
			return fmt.Errorf("the run's start never read its repo: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	hangUp()
	err := <-ended
	// The server sees the connection close and ends the request's context
	// before the held read goes on.
	time.Sleep(time.Second)
	return err
}

// waitFor polls cond until it holds, failing with where the flow stands
// when its time runs out.
func (f *flow) waitFor(what string, cond func() (bool, error)) {
	f.t.Helper()
	for {
		ok, err := cond()
		if err == nil && ok {
			return
		}
		select {
		case <-f.ctx.Done():
			msg := fmt.Sprintf("timed out waiting for %s", what)
			if err != nil {
				msg += fmt.Sprintf(" (last error: %v)", err)
			}
			f.t.Fatalf("%s\n%s", msg, f.describe())
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitOut(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
