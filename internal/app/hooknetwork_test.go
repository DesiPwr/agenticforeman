package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/worker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

const hookTestCommand = "go test -run {test} {package}"

// hookCall is one hook of one of DEV-7's agents; in builds its input for
// the agent's worktree root.
type hookCall struct {
	name, role, event string
	in                func(root string) any
}

// hookCalls are hooks whose answers come from the store, the worktree, or
// both: the same table runs through afm hook on the conductor and through
// a worker.
var hookCalls = []hookCall{
	{"an edit in a surface with no lease", "builder", hub.HookPreToolUse, func(root string) any {
		return map[string]any{"tool_name": "Edit", "cwd": root, "tool_input": map[string]string{"file_path": filepath.Join(root, "api", "invoice.go")}}
	}},
	{"an edit in no surface", "builder", hub.HookPreToolUse, func(root string) any {
		return map[string]any{"tool_name": "Edit", "cwd": root, "tool_input": map[string]string{"file_path": filepath.Join(root, "web", "page.go")}}
	}},
	{"a commit with check output in the worktree", "builder", hub.HookPreToolUse, func(root string) any {
		return map[string]any{"tool_name": "Bash", "cwd": root, "tool_use_id": "t1", "tool_input": map[string]string{"command": "git add -A && git commit -m mine"}}
	}},
	{"QA's test command with a flag added", "qa", hub.HookPreToolUse, func(root string) any {
		return map[string]any{"tool_name": "Bash", "cwd": root, "tool_input": map[string]string{"command": "go test -run TestX -o /tmp/x ./internal/x"}}
	}},
	{"QA's command it was not granted", "qa", hub.HookPreToolUse, func(root string) any {
		return map[string]any{"tool_name": "Bash", "cwd": root, "tool_input": map[string]string{"command": "rm -rf build"}}
	}},
	{"the reviewer writing a file", "reviewer", hub.HookPreToolUse, func(root string) any {
		return map[string]any{"tool_name": "Write", "cwd": root, "tool_input": map[string]string{"file_path": filepath.Join(root, "fix.go")}}
	}},
	{"the reviewer pushing", "reviewer", hub.HookPreToolUse, func(root string) any {
		return map[string]any{"tool_name": "Bash", "cwd": root, "tool_input": map[string]string{"command": "git push origin HEAD"}}
	}},
	{"a builder's shell command, before", "builder", hub.HookPreToolUse, func(root string) any {
		return map[string]any{"tool_name": "Bash", "cwd": root, "tool_use_id": "t2", "tool_input": map[string]string{"command": "touch made.txt"}}
	}},
	{"a builder's shell command, after", "builder", hub.HookPostToolUseFailure, func(root string) any {
		_ = os.WriteFile(filepath.Join(root, "made.txt"), []byte("made\n"), 0o600) // what the command wrote
		return map[string]any{"tool_name": "Bash", "cwd": root, "tool_use_id": "t2", "tool_input": map[string]string{"command": "touch made.txt"},
			"error": "exit 1"}
	}},
	{"a stop with a blocking message open", "builder", hub.HookStop, func(string) any {
		return map[string]any{"stop_hook_active": false}
	}},
	{"a message delivered after a tool call", "builder", hub.HookPostToolUse, func(root string) any {
		return map[string]any{"tool_name": "Read", "cwd": root, "tool_input": map[string]string{"file_path": filepath.Join(root, "README.md")}}
	}},
}

// hookSide is one conductor's store, readied as the table needs, and a
// worktree of DEV-7 in which a check wrote tests/.logs/api.log.
type hookSide struct {
	st    *store.Store
	path  string
	run   store.Run
	lease store.MachineLease
	root  string
}

func newHookSide(ctx context.Context, t *testing.T) hookSide {
	t.Helper()
	st, path, run, lease := hubStore(ctx, t)
	if err := st.SaveSurface(ctx, store.Surface{RunID: run.ID, Name: "invoice-api", Paths: []string{"api/"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SendMessage(ctx, store.Message{RunID: run.ID, From: "architect", To: "builder-DEV-7", Kind: store.KindBlocking,
		Body: "rename the field"}); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	hookGit(t, root, "init", "-q", "-b", "main")
	hookGit(t, root, "config", "user.name", "Test")
	hookGit(t, root, "config", "user.email", "test@example.com")
	hookWrite(t, root, "README.md", "base\n")
	hookGit(t, root, "add", ".")
	hookGit(t, root, "commit", "-q", "-m", "base")
	files, err := checkoutput.Around(ctx, root, func() { hookWrite(t, root, "tests/.logs/api.log", "log\n") })
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(checkoutput.Wrote{Check: "make test", Files: files})
	if _, err := st.AppendEvent(ctx, store.Event{RunID: run.ID, Kind: checkoutput.EventWrote, Subject: "DEV-7", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
	return hookSide{st: st, path: path, run: run, lease: lease, root: root}
}

func hookGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func hookWrite(t *testing.T, dir, name, body string) {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// answer runs one hook and returns what it wrote, or its error.
func (h hookSide) answer(ctx context.Context, t *testing.T, o cli.HookOptions, c hookCall) string {
	t.Helper()
	in, _ := json.Marshal(c.in(h.root))
	o.Event, o.Root = c.event, h.root
	o.TestCommand, o.Granted = hookTestCommand, []string{"go test *"}
	var out bytes.Buffer
	if err := Hook(ctx, o, bytes.NewReader(in), &out); err != nil {
		return "error: " + err.Error()
	}
	return strings.TrimSpace(out.String())
}

// conductorFor serves side's store as a conductor would to its workers.
func conductorFor(t *testing.T, side hookSide) string {
	t.Helper()
	b := newBackend(side.st, backendConfig{})
	s, err := api.NewServer(b, api.ServerConfig{Token: conductorToken, MachineAuth: b.machineAuth})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts.URL
}

// afm's hooks answer an agent on a worker, decided by the conductor, as
// they answer one on the conductor: the same refusals, holds and messages,
// and the check output put back in the worker's worktree.
func TestHooksAnswerAlikeOnTheConductorAndOnAWorker(t *testing.T) {
	ctx := context.Background()
	local, remote := newHookSide(ctx, t), newHookSide(ctx, t)
	url := conductorFor(t, remote)
	tokens := map[string]string{}
	for _, role := range []string{"builder", "qa", "reviewer"} {
		tok, err := local.st.IssueHubToken(ctx, store.HubToken{RunID: local.run.ID, Role: role, Agent: role + "-DEV-7", Ticket: "DEV-7"})
		if err != nil {
			t.Fatal(err)
		}
		tokens[role] = tok
	}
	for _, c := range hookCalls {
		want := local.answer(ctx, t, cli.HookOptions{Store: local.path, RunID: local.run.ID, Token: tokens[c.role]}, c)
		got := remote.answer(ctx, t, cli.HookOptions{Conductor: url, Machine: "ann", Lease: remote.lease.ID, Role: c.role,
			Ticket: "DEV-7", Credential: bearer(conductorToken)}, c)
		if got != want {
			t.Errorf("%s differs:\nworker:    %s\nconductor: %s", c.name, got, want)
		}
		if quiet := strings.Contains(c.name, "no surface") || strings.Contains(c.name, "shell command"); (want == "") != quiet {
			t.Errorf("%s: the conductor's hook answered %q; the table wants it quiet only for the calls it lets go", c.name, want)
		}
	}
	for _, side := range []hookSide{local, remote} {
		if _, err := os.Stat(filepath.Join(side.root, "tests", ".logs", "api.log")); !os.IsNotExist(err) {
			t.Errorf("the check's output in %s was not put back: %v", side.root, err)
		}
	}
	for _, kind := range []string{hub.EventEditBlocked, hub.EventCommitRefused, hub.EventStopBlocked, checkoutput.EventBuilderWrote} {
		if n := countKind(ctx, t, remote, kind); n != 1 {
			t.Errorf("the conductor recorded %d %s events for the worker's agent; want 1", n, kind)
		}
	}
}

func countKind(ctx context.Context, t *testing.T, side hookSide, kind string) int {
	t.Helper()
	evs, err := side.st.ListEvents(ctx, side.run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

// The conductor refuses a hook it cannot decide as afm hook would: an
// agent role no worker runs, an unknown event, facts that are not JSON or
// a test command that does not parse, each saying why.
func TestTheConductorRefusesAHookItCannotDecide(t *testing.T) {
	ctx := context.Background()
	side := newHookSide(ctx, t)
	c := worker.NewClient(conductorFor(t, side), "ann", bearer(conductorToken), nil)
	for _, tt := range []struct {
		name string
		call workerproto.HookCall
		want string
	}{
		{"an architect", workerproto.HookCall{Role: "architect", Event: hub.HookStop, Input: "{}"}, "architect"},
		{"an unknown event", workerproto.HookCall{Role: "builder", Event: "session-start", Input: "{}"}, "session-start"},
		{"facts not JSON", workerproto.HookCall{Role: "builder", Event: hub.HookStop, Input: "{}", Facts: json.RawMessage(`"x"`)}, "facts"},
		{"a bad test command", workerproto.HookCall{Role: "qa", Event: hub.HookStop, Input: "{}", TestCommand: "go test"}, "test command"},
	} {
		tt.call.Lease = side.lease.ID
		if _, err := c.Hook(ctx, &tt.call); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v; want it refused naming %q", tt.name, err, tt.want)
		}
	}
}

// A hook under a lease the conductor took back is refused: afm hook fails,
// so the CLI blocks the call, and nothing is recorded for the ticket.
func TestAHookUnderALeaseTakenBackIsRefused(t *testing.T) {
	ctx := context.Background()
	side := newHookSide(ctx, t)
	if err := side.st.RevokeMachineLease(ctx, side.lease.ID, "reassigned"); err != nil {
		t.Fatal(err)
	}
	url := conductorFor(t, side)
	got := side.answer(ctx, t, cli.HookOptions{Conductor: url, Machine: "ann", Lease: side.lease.ID, Role: "builder",
		Ticket: "DEV-7", Credential: bearer(conductorToken)}, hookCalls[0])
	if !strings.HasPrefix(got, "error:") || !strings.Contains(got, "reassigned") {
		t.Errorf("a hook under a lease taken back = %q; want it refused saying why", got)
	}
	if n := countKind(ctx, t, side, hub.EventEditBlocked); n != 0 {
		t.Errorf("%d edit_blocked events recorded under a lease taken back; want none", n)
	}
}
