package hub

import (
	"encoding/json"
	"strings"
	"testing"
)

// A builder's pack tool that cannot reach its service, such as a staging
// database behind a VPN that is off, is told to the builder as unreachable
// and recorded for its ticket's stall. Any other failure, afm's own tools
// and other roles are left alone.
func TestAnUnreachableBuilderToolIsToldAndRecorded(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	qa := f.server(t, RoleQA, "qa-DEV-1", "DEV-1")
	root := t.TempDir()
	failed := func(tool, msg string) string {
		b, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": map[string]string{"sql": "explain select 1"}, "error": msg})
		return string(b)
	}

	out := hook(t, builder, HookPostToolUseFailure, root, failed("mcp__pg__query", "connect ECONNREFUSED 10.0.0.5:5432"))
	sp := specific(out)
	text, _ := sp["additionalContext"].(string)
	if sp["hookEventName"] != "PostToolUseFailure" {
		t.Errorf("hook wrote %v, want PostToolUseFailure output", out)
	}
	for _, want := range []string{"mcp__pg__query", "unreachable", "ECONNREFUSED", "blocked"} {
		if !strings.Contains(text, want) {
			t.Errorf("additionalContext %q, want it to say %q", text, want)
		}
	}
	ev := f.eventsOf(t, EventToolUnreachable)
	if len(ev) != 1 || ev[0].Subject != "DEV-1" || !strings.Contains(ev[0].Body, "mcp__pg__query") {
		t.Fatalf("unreachable events = %+v, want one for DEV-1 naming the tool", ev)
	}

	// An error in the response of a call that did not fail counts too.
	resp, _ := json.Marshal(map[string]any{"tool_name": "mcp__pg__query",
		"tool_response": []map[string]string{{"type": "text", "text": "Error: could not connect to server: Connection timed out"}}})
	if out := hook(t, builder, HookPostToolUse, root, string(resp)); !strings.Contains(specificText(out), "unreachable") {
		t.Errorf("PostToolUse with a connection error = %v, want it told as unreachable", out)
	}

	for _, tt := range []struct {
		name, event, in string
		s               *Server
	}{
		{"a query error", HookPostToolUseFailure, failed("mcp__pg__query", `syntax error at or near "selec"`), builder},
		{"afm's own tool", HookPostToolUseFailure, failed("mcp__afm__run_check", "connection refused"), builder},
		{"not a builder", HookPostToolUseFailure, failed("mcp__pg__query", "connection refused"), qa},
		{"rows that mention a timeout", HookPostToolUse,
			`{"tool_name":"mcp__pg__query","tool_response":[{"type":"text","text":"setting | statement_timeout\n"}]}`, builder},
	} {
		if out := hook(t, tt.s, tt.event, root, tt.in); out != nil {
			t.Errorf("%s: hook wrote %v, want nothing", tt.name, out)
		}
	}
	if ev := f.eventsOf(t, EventToolUnreachable); len(ev) != 2 {
		t.Errorf("%d unreachable events, want 2", len(ev))
	}
}

func specificText(out map[string]any) string {
	s, _ := specific(out)["additionalContext"].(string)
	return s
}

// The gate reviewer's pack tool that cannot reach its service is recorded
// for its ticket with the server it belongs to, so afm holds the ticket
// for the operator; the reviewer is told to report it as not run. A server
// that is not connected counts too.
func TestAnUnreachableGateToolIsToldAndRecorded(t *testing.T) {
	f := newFixture(t)
	reviewer := f.server(t, RoleReviewer, "reviewer-DEV-1", "DEV-1")
	root := t.TempDir()
	in, _ := json.Marshal(map[string]any{"tool_name": "mcp__staging-db__explain", "error": "connect ETIMEDOUT 10.0.0.9:5432"})
	text := specificText(hook(t, reviewer, HookPostToolUseFailure, root, string(in)))
	for _, want := range []string{"mcp__staging-db__explain", "unreachable", "not run", "staging-db"} {
		if !strings.Contains(text, want) {
			t.Errorf("additionalContext %q, want it to say %q", text, want)
		}
	}
	if strings.Contains(text, "afm-report") {
		t.Errorf("additionalContext %q tells the reviewer to write a builder's report", text)
	}
	in, _ = json.Marshal(map[string]any{"tool_name": "mcp__staging-db__explain", "error": `MCP server "staging-db" is not connected`})
	if text := specificText(hook(t, reviewer, HookPostToolUseFailure, root, string(in))); !strings.Contains(text, "unreachable") {
		t.Errorf("a server not connected = %q, want it told as unreachable", text)
	}
	ev := f.eventsOf(t, EventToolUnreachable)
	if len(ev) != 2 {
		t.Fatalf("unreachable events = %+v, want two", ev)
	}
	var b UnreachableBody
	if err := json.Unmarshal([]byte(ev[0].Body), &b); err != nil || b.Server != "staging-db" || b.Ticket != "DEV-1" || b.Agent != "reviewer-DEV-1" {
		t.Errorf("event body = %+v (%v), want the server, ticket and reviewer", b, err)
	}
}
