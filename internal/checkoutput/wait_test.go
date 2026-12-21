package checkoutput

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A command is over once the CLI's transcript holds its call's result, and
// not before: the call itself, or progress naming its id, says nothing.
func TestCallOverReadsTheTranscriptForTheCallsResult(t *testing.T) {
	const call = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"go test"}}]}}`
	const progress = `{"type":"progress","toolUseID":"toolu_1","data":{"type":"bash_progress","output":"ok"}}`
	const result = `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","is_error":true,"content":"Exit code 1"}]}}`
	const other = `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_2","content":"ok"}]}}`
	for _, tt := range []struct {
		name  string
		lines []string
		want  bool
	}{
		{"its result", []string{call, progress, result}, true},
		{"the call only", []string{call}, false},
		{"progress naming it", []string{call, progress}, false},
		{"another call's result", []string{call, other}, false},
		{"a line that is not JSON", []string{call, "toolu_1 tool_result"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.jsonl")
			if err := os.WriteFile(path, []byte(strings.Join(tt.lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := callOver(path, "toolu_1"); got != tt.want {
				t.Errorf("callOver = %v, want %v", got, tt.want)
			}
		})
	}
	if callOver(filepath.Join(t.TempDir(), "missing.jsonl"), "toolu_1") {
		t.Error("callOver on a missing transcript = true, want the mark to hold")
	}
}
