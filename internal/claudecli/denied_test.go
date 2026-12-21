package claudecli

import (
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// a tool call the CLI refuses because the turn's allowed tools
// do not name it is reported as a tool_denied event naming the tool, so
// afm can say so rather than leave it to read as a service that is down.
// Another failed call, or a refusal for a reason other than not granted,
// is no such event.
func TestAToolRefusedAsNotGrantedIsReported(t *testing.T) {
	t.Parallel()
	refusal := "Claude requested permissions to use mcp__pg__query, but you haven't granted it yet."
	lines := []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"mcp__pg__query","input":{"sql":"EXPLAIN x"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","is_error":true,"content":"` + refusal + `"}]}}`,
		// The same refusal as text blocks, for a tool whose call afm did not see.
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_9","is_error":true,` +
			`"content":[{"type":"text","text":"Claude requested permissions to use mcp__docs__search, but you haven't granted it yet."}]}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_2","name":"mcp__pg__query","input":{}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_2","is_error":true,"content":"connect ECONNREFUSED"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_3","content":"rows mention haven't granted it yet"}]}}`,
	}
	var denied []runtime.Event
	readStream(strings.NewReader(strings.Join(lines, "\n")+"\n"), func(ev runtime.Event) {
		if ev.Kind == runtime.EventToolDenied {
			denied = append(denied, ev)
		}
	}, nil)
	if len(denied) != 2 {
		t.Fatalf("denied events = %+v, want two", denied)
	}
	if denied[0].Tool != "mcp__pg__query" || denied[0].Text != refusal {
		t.Errorf("first denied = %+v, want mcp__pg__query with the CLI's words", denied[0])
	}
	if denied[1].Tool != "mcp__docs__search" {
		t.Errorf("second denied = %+v, want the tool its words name", denied[1])
	}
}
