package claudecli

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

const pgServer = `{"command":"pg-mcp","args":["--read-only"]}`

// A builder's MCP config holds the operator's servers its pack tools
// belong to, beside afm's hub, and still loads no other; other roles get
// the hub only. A builder with such servers also has its failed tool
// calls hooked, so an unreachable service reaches it.
func TestAdapterGivesBuildersThePacksMCPServers(t *testing.T) {
	h := testAdapter(t)
	h.a.cfg.BuilderServers = map[string]json.RawMessage{"pg": json.RawMessage(pgServer)}
	for _, tt := range []struct {
		agent      runtime.Agent
		wantServer []string
		wantFail   bool
	}{
		{builderAgent, []string{"afm", "pg"}, true},
		{runtime.Agent{Role: "qa", Name: "qa-DEV-1", Ticket: "DEV-1"}, []string{"afm"}, false},
	} {
		if _, err := h.a.Start(context.Background(), runtime.Request{Dir: t.TempDir(), Prompt: "ok hub", Agent: tt.agent}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		fr := readRecord(t, h.rec, "hub")
		servers := mcpServersOf(t, fr.MCPConfig)
		if got := slices.Sorted(maps.Keys(servers)); !slices.Equal(got, tt.wantServer) {
			t.Errorf("%s: MCP servers = %q, want %q", tt.agent.Role, got, tt.wantServer)
		}
		if p := servers["pg"]; p != nil && string(p) != pgServer {
			t.Errorf("pg server = %s, want it as the operator configured it", p)
		}
		if !slices.Contains(fr.Args, "--strict-mcp-config") {
			t.Errorf("%s: args %q, want --strict-mcp-config", tt.agent.Role, fr.Args)
		}
		if got := failureMatcher(t, fr.Settings) == "Bash|mcp__.*"; got != tt.wantFail {
			t.Errorf("%s: failed MCP calls hooked = %v, want %v", tt.agent.Role, got, tt.wantFail)
		}
	}
}

func mcpServersOf(t *testing.T, config string) map[string]json.RawMessage {
	t.Helper()
	var cfg struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(config), &cfg); err != nil {
		t.Fatalf("MCP config %q: %v", config, err)
	}
	return cfg.MCPServers
}

// failureMatcher is the tools the PostToolUseFailure hook runs on.
func failureMatcher(t *testing.T, settings string) string {
	t.Helper()
	var s struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(settings), &s); err != nil {
		t.Fatalf("settings %q: %v", settings, err)
	}
	m := s.Hooks["PostToolUseFailure"]
	if len(m) != 1 {
		return ""
	}
	return m[0].Matcher
}

const stagingServer = `{"command":"staging-mcp"}`

// The reviewer that runs a pack's gate_skill gets the operator's servers
// its gate_tools name, and no builder's; a reviewer or QA of a run whose
// pack has no gate tools gets none.
func TestAdapterGivesTheGateReviewerOnlyItsGateServers(t *testing.T) {
	reviewer := runtime.Agent{Role: "reviewer", Name: "reviewer-DEV-1", Ticket: "DEV-1"}
	qa := runtime.Agent{Role: "qa", Name: "qa-DEV-1", Ticket: "DEV-1"}
	for _, tt := range []struct {
		name       string
		gate       map[string]json.RawMessage
		agent      runtime.Agent
		wantServer []string
		wantFail   bool
	}{
		{"gate reviewer", map[string]json.RawMessage{"staging": json.RawMessage(stagingServer)}, reviewer, []string{"afm", "staging"}, true},
		{"gate run's QA", map[string]json.RawMessage{"staging": json.RawMessage(stagingServer)}, qa, []string{"afm"}, false},
		{"gate run's builder", map[string]json.RawMessage{"staging": json.RawMessage(stagingServer)}, builderAgent, []string{"afm", "pg"}, true},
		{"reviewer with no gate", nil, reviewer, []string{"afm"}, false},
	} {
		h := testAdapter(t)
		h.a.cfg.BuilderServers = map[string]json.RawMessage{"pg": json.RawMessage(pgServer)}
		h.a.cfg.GateServers = tt.gate
		if _, err := h.a.Start(context.Background(), runtime.Request{Dir: t.TempDir(), Prompt: "ok hub", Agent: tt.agent}); err != nil {
			t.Fatalf("%s: Start: %v", tt.name, err)
		}
		fr := readRecord(t, h.rec, "hub")
		servers := mcpServersOf(t, fr.MCPConfig)
		if got := slices.Sorted(maps.Keys(servers)); !slices.Equal(got, tt.wantServer) {
			t.Errorf("%s: MCP servers = %q, want %q", tt.name, got, tt.wantServer)
		}
		if s := servers["staging"]; s != nil && string(s) != stagingServer {
			t.Errorf("%s: staging server = %s, want it as the operator configured it", tt.name, s)
		}
		if !slices.Contains(fr.Args, "--strict-mcp-config") {
			t.Errorf("%s: args %q, want --strict-mcp-config", tt.name, fr.Args)
		}
		if got := failureMatcher(t, fr.Settings) == "Bash|mcp__.*"; got != tt.wantFail {
			t.Errorf("%s: failed MCP calls hooked = %v, want %v", tt.name, got, tt.wantFail)
		}
	}
}
