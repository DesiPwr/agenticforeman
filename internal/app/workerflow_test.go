package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The worker's own secrets, in its environment. None may cross the wire.
var workerSecrets = map[string]string{
	"ANTHROPIC_API_KEY":     "sk-ant-worker-secret-0001",
	"GH_TOKEN":              "ghp_workersecret0002",
	"AWS_SECRET_ACCESS_KEY": "aws-worker-secret-0003",
}

// conductorToken is the conductor's API token, which may travel only in
// the Authorization header.
const conductorToken = "conductor-api-token-0004"

// wire records every request and answer between a worker and the
// conductor, as a test proxy in front of the conductor's API.
type wire struct {
	mu  sync.Mutex
	msg []string
}

type exchange struct {
	http.ResponseWriter
	body bytes.Buffer
}

func (e *exchange) Write(b []byte) (int, error) {
	e.body.Write(b)
	return e.ResponseWriter.Write(b) //nolint:wrapcheck // a test proxy
}

func (w *wire) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		var head strings.Builder
		for k, v := range r.Header {
			if k != "Authorization" {
				fmt.Fprintf(&head, "%s: %s\n", k, strings.Join(v, ","))
			}
		}
		e := &exchange{ResponseWriter: rw}
		next.ServeHTTP(e, r)
		if !strings.HasPrefix(r.URL.Path, "/workers/") {
			return // the operator's own calls, such as afm reply
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		w.msg = append(w.msg, r.Method+" "+r.URL.String()+"\n"+head.String()+string(body), e.body.String())
	})
}

func (w *wire) messages() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.msg)
}

// prsOpened is fake GitHub: it records each pull request the conductor opens.
type prsOpened struct {
	mu     sync.Mutex
	opened []github.NewPR
}

func (p *prsOpened) Create(_ context.Context, n github.NewPR) (github.PR, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.opened = append(p.opened, n)
	return github.PR{Number: 40 + len(p.opened), URL: "https://github.com/acme/web/pull/" + strconv.Itoa(40+len(p.opened))}, nil
}

func (p *prsOpened) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.opened)
}

// fakeClaude plays the worker's agents. The builder's first turn commits a
// file, asks the operator a question and reports blocked; its second needs
// the answer in its prompt, runs a check through the hub, commits again and
// reports done. QA and the reviewer find nothing.
type fakeClaude struct {
	t       *testing.T
	mu      sync.Mutex
	turns   int
	checked string
	prompts []string
	hooked  string // what the builder's edit hook answered
}

func (f *fakeClaude) Name() string                       { return "claude" }
func (f *fakeClaude) Capabilities() []runtime.Capability { return nil }
func (f *fakeClaude) Start(ctx context.Context, r runtime.Request) (runtime.Result, error) {
	return f.turn(ctx, r)
}
func (f *fakeClaude) Resume(ctx context.Context, r runtime.Request) (runtime.Result, error) {
	return f.turn(ctx, r)
}

func (f *fakeClaude) turn(ctx context.Context, r runtime.Request) (runtime.Result, error) {
	session := "s-" + r.Agent.Name
	if r.OnEvent != nil {
		r.OnEvent(runtime.Event{Kind: runtime.EventSession, SessionID: session})
		defer r.OnEvent(runtime.Event{Kind: runtime.EventTurnEnd, Text: "turn over"})
	}
	switch r.Agent.Role {
	case hub.RoleQA:
		return runtime.Result{SessionID: session, Text: "Tested.\n\n```afm-qa\n{\"findings\": []}\n```"}, nil
	case hub.RoleReviewer:
		return runtime.Result{SessionID: session, Text: "Reviewed.\n\n```afm-review\n{\"findings\": []}\n```"}, nil
	}
	f.mu.Lock()
	f.turns++
	n := f.turns
	f.prompts = append(f.prompts, r.Prompt)
	f.mu.Unlock()
	if n == 1 {
		return f.ask(ctx, r, session)
	}
	if !strings.Contains(r.Prompt, "Blue") {
		return runtime.Result{}, fmt.Errorf("the operator's answer did not reach the builder: %q", r.Prompt)
	}
	out, err := callHub(ctx, r, "run_check", map[string]string{"check": "make test"})
	if err != nil {
		return runtime.Result{}, err
	}
	f.mu.Lock()
	f.checked = out
	f.mu.Unlock()
	if err := writeAndCommit(ctx, r.Dir, "colour.txt", "blue\n", "feat(widgets): DEV-7 blue widgets"); err != nil {
		return runtime.Result{}, err
	}
	return runtime.Result{SessionID: session, Report: &runtime.Report{Status: "done", Summary: "built the blue widgets"}}, nil
}

// ask is the builder's first turn: it tries an edit outside its surface,
// commits the widgets and asks the operator their colour.
func (f *fakeClaude) ask(ctx context.Context, r runtime.Request, session string) (runtime.Result, error) {
	edit := map[string]any{"tool_name": "Edit", "cwd": r.Dir, "tool_input": map[string]string{"file_path": filepath.Join(r.Dir, "api", "invoice.go")}}
	out, err := runHook(ctx, r, "PreToolUse", edit)
	if err != nil {
		return runtime.Result{}, err
	}
	f.mu.Lock()
	f.hooked = out
	f.mu.Unlock()
	if err := writeAndCommit(ctx, r.Dir, "widgets.txt", "widgets\n", "feat(widgets): DEV-7 widgets"); err != nil {
		return runtime.Result{}, err
	}
	if _, err := callHub(ctx, r, "send", map[string]string{"to": hub.Operator, "kind": "question", "body": "Which colour are the widgets?"}); err != nil {
		return runtime.Result{}, err
	}
	return runtime.Result{SessionID: session, Report: &runtime.Report{Status: "blocked", Summary: "asked the operator"}}, nil
}

// writeAndCommit writes one file in dir and commits it, as a builder does.
func writeAndCommit(ctx context.Context, dir, name, body, msg string) error {
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return commitAs(ctx, dir, msg, name)
}

// callHub calls one hub tool as the agent does: through the MCP server its
// turn was given, run here in-process as afm hub.
func callHub(ctx context.Context, r runtime.Request, tool string, args any) (string, error) {
	i := slices.Index(r.Args, "--mcp-config")
	if i < 0 || i+1 >= len(r.Args) || !slices.Contains(r.Args, "--strict-mcp-config") {
		return "", fmt.Errorf("the turn was given no strict MCP config: %v", r.Args)
	}
	raw, err := os.ReadFile(r.Args[i+1])
	if err != nil {
		return "", fmt.Errorf("read the MCP config: %w", err)
	}
	var cfg struct {
		MCPServers map[string]struct {
			Args []string          `json:"args"`
			Env  map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", fmt.Errorf("decode the MCP config: %w", err)
	}
	srv, ok := cfg.MCPServers[hub.MCPServer]
	if !ok || len(cfg.MCPServers) != 1 {
		return "", fmt.Errorf("the MCP config holds %v, not only afm's hub", cfg.MCPServers)
	}
	call, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args}})
	if err != nil {
		return "", fmt.Errorf("encode the call: %w", err)
	}
	var out, errOut bytes.Buffer
	a := cli.App{HubFn: Hub, Stdin: bytes.NewReader(append(call, '\n')), Stdout: &out, Stderr: &errOut,
		Getenv: func(k string) string { return srv.Env[k] }}
	if code := a.Run(ctx, srv.Args); code != 0 {
		return "", fmt.Errorf("afm hub exited %d: %s", code, errOut.String())
	}
	var resp struct {
		Result hub.Result `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		return "", fmt.Errorf("read the hub's answer %q: %w", out.String(), err)
	}
	if resp.Error != nil || resp.Result.IsError {
		return "", fmt.Errorf("%s refused: %v %s", tool, resp.Error, resp.Result.Text())
	}
	return resp.Result.Text(), nil
}

func flowGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// remoteWithMain is a bare repository with one commit on main, standing in
// for GitHub's.
func remoteWithMain(t *testing.T) string {
	t.Helper()
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@x")
	}
	dir := t.TempDir()
	remote := filepath.Join(dir, "remote.git")
	flowGit(t, dir, "init", "-q", "--bare", "-b", "main", remote)
	seed := filepath.Join(dir, "seed")
	flowGit(t, dir, "clone", "-q", remote, seed)
	flowGit(t, seed, "commit", "-q", "--allow-empty", "-m", "first")
	flowGit(t, seed, "push", "-q", "origin", "HEAD:main")
	return remote
}

// A ticket built on a worker: the worker asks for work, its builder's
// question reaches the conductor's inbox and the operator's reply reaches
// the builder, its check runs where the worktree is with the record on the
// conductor, its branch is pushed after every builder turn, the conductor
// opens the pull request, its timeline holds every step, and no secret of
// the worker's crosses the wire.
func TestATicketBuiltOnAWorker(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	f := newFlow(ctx, t, "ann")
	if err := f.st.SaveSurface(ctx, store.Surface{RunID: f.run.ID, Name: "invoice-api", Paths: []string{"api/"}}); err != nil {
		t.Fatal(err)
	}
	claude := &fakeClaude{t: t}
	f.startWorker(ctx, "ann", claude)
	built := f.build(ctx, "ann")

	// The builder's question lands in the conductor's inbox, and the
	// operator answers it as afm reply does.
	operator, err := api.NewClient(f.ts.URL, conductorToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	question := awaitQuestion(ctx, t, operator, f.run.ID)
	if _, err := operator.Reply(ctx, api.RunRef(f.run.ID), question, api.SayOptions{Body: "Blue, please."}); err != nil {
		t.Fatalf("reply: %v", err)
	}
	b := <-built
	if b.err != nil {
		t.Fatalf("Build: %v", b.err)
	}
	if b.pr.Number != 41 || f.prs.count() != 1 {
		t.Errorf("pull request %+v, %d opened; want #41, the only one", b.pr, f.prs.count())
	}
	// The builder's hooks are afm's, decided by the conductor: its edit in
	// a surface its ticket holds no lease on is blocked and recorded there.
	if !strings.Contains(claude.hooked, `"deny"`) || !strings.Contains(claude.hooked, "invoice-api") {
		t.Errorf("the builder's edit hook answered %q; want it denied for the surface", claude.hooked)
	}
	if !strings.Contains(claude.checked, "passed") {
		t.Errorf("run_check through the hub answered %q; want the check passed", claude.checked)
	}
	head := flowGit(t, f.remote, "rev-parse", "refs/heads/afm/dev-7")
	for _, name := range []string{"widgets.txt", "colour.txt"} {
		flowGit(t, f.remote, "cat-file", "-e", head+":"+name)
	}
	evs, err := f.st.ListEvents(ctx, f.run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantRecord(t, evs, head)
	wantTimeline(t, f.run, evs)
	wantNoSecrets(t, f.wire.messages())
}

// wantRecord checks the conductor's record of the build: a push after each
// builder turn, the remote advancing to head, and every step kept.
func wantRecord(t *testing.T, evs []store.Event, head string) {
	t.Helper()
	var pushedHeads []string
	var kinds []string
	for _, e := range evs {
		kinds = append(kinds, e.Kind)
		if e.Kind == conductor.EventPushed {
			pushedHeads = append(pushedHeads, readWorker(e.Body).Head)
		}
	}
	if len(pushedHeads) < 2 || pushedHeads[0] == pushedHeads[1] || pushedHeads[len(pushedHeads)-1] != head {
		t.Errorf("pushed heads %v; want the remote ref to advance after each builder turn, ending at %s", pushedHeads, head)
	}
	for _, k := range []string{conductor.EventGranted, conductor.EventResult, conductor.EventPROpened, checkrun.EventChecks,
		checkrun.EventRequested, checkrun.EventFinished, "qa_findings", "review_findings", "agent_session", "agent_turn_end",
		hub.EventEditBlocked} {
		if !slices.Contains(kinds, k) {
			t.Errorf("the conductor's record lacks %s: %v", k, kinds)
		}
	}
}

// wantTimeline checks the ticket's timeline holds the worker build's steps.
func wantTimeline(t *testing.T, run store.Run, evs []store.Event) {
	t.Helper()
	var titles []string
	for _, s := range timeline(run, store.Ticket{Key: "DEV-7"}, evs, time.Now()) {
		titles = append(titles, s.Title)
	}
	for _, want := range []string{"Granted to ann to build", "ann pushed afm/dev-7", "ann reported done", "ann's build opened pull request #41"} {
		if !slices.Contains(titles, want) {
			t.Errorf("the timeline lacks %q: %v", want, titles)
		}
	}
}

// wantNoSecrets checks no message on the wire holds a secret of the
// worker's, or the conductor's token outside the Authorization header.
func wantNoSecrets(t *testing.T, msgs []string) {
	t.Helper()
	if len(msgs) == 0 {
		t.Fatal("no message crossed the wire")
	}
	for _, m := range msgs {
		for name, secret := range workerSecrets {
			if strings.Contains(m, secret) {
				t.Errorf("the worker's %s crossed the wire: %s", name, m)
			}
		}
		if strings.Contains(m, conductorToken) {
			t.Errorf("the conductor's token crossed the wire outside the Authorization header: %s", m)
		}
	}
}

// awaitQuestion is the id of the first question waiting in the operator's
// inbox of run.
func awaitQuestion(ctx context.Context, t *testing.T, c *api.Client, run int64) int64 {
	t.Helper()
	for {
		items, err := c.Inbox(ctx, api.RunRef(run))
		if err != nil {
			t.Fatalf("inbox: %v", err)
		}
		for _, it := range items {
			if it.Message != 0 && strings.Contains(it.Text, "Which colour") {
				return it.Message
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the builder's question never reached the inbox: %+v", items)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func readWorker(body string) workerBody {
	var b workerBody
	_ = json.Unmarshal([]byte(body), &b)
	return b
}
