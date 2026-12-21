package worker

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// seenTurn is what an agent's turn was started with, its files read while
// they exist.
type seenTurn struct {
	args     []string
	env      []string
	mcp      map[string]map[string]json.RawMessage
	settings map[string]json.RawMessage
}

// recorder is a runtime that keeps what each turn was given.
type recorder struct{ seen []seenTurn }

func (r *recorder) Name() string                       { return "claude" }
func (r *recorder) Capabilities() []runtime.Capability { return nil }
func (r *recorder) Resume(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	return r.Start(ctx, req)
}

func (r *recorder) Start(_ context.Context, req runtime.Request) (runtime.Result, error) {
	s := seenTurn{args: req.Args, env: req.Env}
	if i := slices.Index(req.Args, "--mcp-config"); i >= 0 {
		b, _ := os.ReadFile(req.Args[i+1])
		_ = json.Unmarshal(b, &s.mcp)
	}
	if i := slices.Index(req.Args, "--settings"); i >= 0 {
		b, _ := os.ReadFile(req.Args[i+1])
		_ = json.Unmarshal(b, &s.settings)
	}
	r.seen = append(r.seen, s)
	return runtime.Result{}, nil
}

// An agent on a worker runs with afm's hooks and settings, as the
// conductor's adapter runs its own: every hook decided by the conductor
// under the lease, no AI attribution on commits, the repo's settings kept
// from turning hooks off, and the turn's granted commands for QA. Its MCP
// config holds the operator's servers its role's pack tools need, found on
// this machine, and nothing of the conductor's credential but its file's
// name.
func TestAWorkerAgentRunsWithAfmsHooksAndItsRolesServers(t *testing.T) {
	g := workerproto.WorkGrant{Lease: "L9", Ticket: workerproto.Ticket{Key: "DEV-7"},
		Gate:  workerproto.GateSpec{Connectors: []string{"postgres-stage"}},
		Hooks: workerproto.HookSpec{BuilderConnectors: []string{"linear"}}}
	var asked [][]string
	h := hooks
	h.GrantedEnv = "AFM_HOOK_GRANTED"
	h.Servers = func(_ string, names []string) map[string]json.RawMessage {
		asked = append(asked, names)
		out := map[string]json.RawMessage{}
		for _, n := range names {
			out[n] = json.RawMessage(`{"command":"` + n + `-mcp"}`)
		}
		return out
	}
	rt := &recorder{}
	hubEnv := func(string, string) (string, []string, map[string]string) {
		return "afm", []string{"hub"}, map[string]string{"AFM_CONDUCTOR_TOKEN_FILE": "/home/ann/.afm/conductor.token"}
	}
	a := &agents{rt: rt, c: NewClient("http://x", "ann", token("t"), nil), g: g, hub: hubEnv, hooks: h}
	root := t.TempDir()
	for _, role := range []string{"builder", "qa", "reviewer"} {
		req := runtime.Request{Dir: root, Agent: runtime.Agent{Role: role, Name: role + "-DEV-7", Ticket: "DEV-7"}}
		if role == "qa" {
			req.Args = []string{"--allowedTools", "Read,Bash(make test)"}
		}
		if _, err := a.Start(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	if len(rt.seen) != 3 {
		t.Fatalf("%d turns ran; want 3", len(rt.seen))
	}
	wantServers := map[string][]string{"builder": {"afm", "linear"}, "qa": {"afm"}, "reviewer": {"afm", "postgres-stage"}}
	for i, role := range []string{"builder", "qa", "reviewer"} {
		wantHooked(t, role, root, rt.seen[i], wantServers[role])
	}
	if !slices.Contains(rt.seen[1].env, "AFM_HOOK_GRANTED=make test") {
		t.Errorf("qa env %v; want its granted command for the hook", rt.seen[1].env)
	}
	if want := [][]string{{"linear"}, {"postgres-stage"}}; len(asked) != 2 || !slices.Equal(asked[0], want[0]) || !slices.Equal(asked[1], want[1]) {
		t.Errorf("servers asked for %v; want %v", asked, want)
	}
	if !strings.Contains(string(rt.seen[0].settings["hooks"]), "mcp__") {
		t.Error("a builder given operator servers has no failure hook for their MCP calls")
	}
}

// wantHooked checks one turn of role, working in root, ran with afm's
// settings and hooks under lease L9, the conductor token file's name in its
// environment, and the MCP servers servers.
func wantHooked(t *testing.T, role, root string, s seenTurn, servers []string) {
	t.Helper()
	if !slices.Contains(s.args, "--settings") || !slices.Contains(s.args, "--strict-mcp-config") {
		t.Fatalf("%s: args %v; want --settings and --strict-mcp-config", role, s.args)
	}
	if got := slices.Sorted(maps.Keys(s.mcp["mcpServers"])); !slices.Equal(got, servers) {
		t.Errorf("%s: MCP servers %v; want %v", role, got, servers)
	}
	if string(s.settings["includeCoAuthoredBy"]) != "false" || string(s.settings["disableAllHooks"]) != "false" {
		t.Errorf("%s: settings %s; want includeCoAuthoredBy and disableAllHooks false", role, s.settings)
	}
	hooksJSON := string(s.settings["hooks"])
	for _, want := range []string{"PreToolUse", "PostToolUse", "PostToolUseFailure", "Stop",
		"afm hook pre-tool-use --lease L9 --role " + role + " --ticket DEV-7 --root " + root} {
		if !strings.Contains(hooksJSON, want) {
			t.Errorf("%s: hooks %s; want %q", role, hooksJSON, want)
		}
	}
	if !slices.Contains(s.env, "AFM_CONDUCTOR_TOKEN_FILE=/home/ann/.afm/conductor.token") {
		t.Errorf("%s: env %v; want the conductor token file's name for the hooks", role, s.env)
	}
}
