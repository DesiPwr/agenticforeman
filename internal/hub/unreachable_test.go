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

// A call that did not fail holds the ticket only when its response is
// itself a connection error, not when the data it returned mentions one.
func TestASuccessfulToolResponseIsUnreachableOnlyWhenItIsAnError(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	blocks := func(text string) any { return []map[string]string{{"type": "text", "text": text}} }

	for _, tt := range []struct {
		name     string
		response any
		want     bool
	}{
		{"a comment that quotes an error", blocks("Comments on ABC-12:\n1. the run stopped: connect ETIMEDOUT"), false},
		{"structured data", blocks(`[{"id":1,"body":"connect ETIMEDOUT 10.0.0.5:5432"}]`), false},
		{"a structured object", blocks(`{"comments":[{"body":"Error: connect ETIMEDOUT"}]}`), false},
		{"a record with an error field", blocks(`{"id":7,"error":"connect ETIMEDOUT"}`), false},
		{"a string result", "2 rows\njob-1 | ETIMEDOUT", false},
		{"rows under an error column", blocks("error_message | count\nconnect ETIMEDOUT | 3"), false},
		{"an object with no error flag", map[string]any{"isError": false, "content": blocks("connect ETIMEDOUT")}, false},
		{"a listing of failed jobs", blocks("Failed jobs in the last hour:\njob-1 connect ETIMEDOUT"), false},
		{"a listing of error logs", blocks("Error logs for ABC-12:\n1. connect ETIMEDOUT"), false},
		{"a one-line count of failed jobs", "Failed jobs with ETIMEDOUT: 3", false},
		{"a one-line count of error logs", "Error logs mentioning ETIMEDOUT: 3", false},
		{"a listing headed like a connection error", blocks("Connection failures for ABC-12:\n1. connect ETIMEDOUT"), false},
		{"a connection error heading", blocks("Connection error: connect ECONNREFUSED 10.0.0.5:5432"), true},
		{"a failed connection", "Connection failed: ETIMEDOUT", true},
		{"a named connection that failed", blocks("Database connection failed: connect ECONNREFUSED 10.0.0.5:5432"), true},
		{"an error while doing something", "Error executing query: could not connect to server", true},
		{"an error with detail below", blocks("Error: connect ETIMEDOUT\n    at TCPConnectWrap.afterConnect"), true},
		{"an error message", blocks("Error: connect ETIMEDOUT 10.0.0.5:5432"), true},
		{"a bare socket error", blocks("connect ECONNREFUSED 10.0.0.5:5432"), true},
		{"a named exception", `OperationalError: could not translate host name "db"`, true},
		{"a client library error", blocks("getaddrinfo ENOTFOUND db.internal"), true},
		{"a server that is not connected", `MCP server "pg" is not connected`, true},
		{"a tool's own wording", blocks("Failed to connect to the database"), true},
		{"an MCP error", "MCP error -32000: Connection refused", true},
		{"an error object", blocks(`{"error":"connect ETIMEDOUT"}`), true},
		{"the MCP error flag", map[string]any{"isError": true, "content": blocks("query failed: connect ETIMEDOUT")}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(tt.response)
			if err != nil {
				t.Fatal(err)
			}
			msg, got := builder.toolUnreachable(HookInput{ToolName: "mcp__pg__query", ToolResponse: raw})
			if got != tt.want {
				t.Errorf("toolUnreachable(%s) = %q, %v, want %v", raw, msg, got, tt.want)
			}
		})
	}
}
