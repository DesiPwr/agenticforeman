package hub

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
)

// commandCase is a builder command ending one way, then a check.
type commandCase struct {
	name string
	// before runs the hooks before the check is asked for; during runs
	// while it waits.
	before, during func(t *testing.T, s *Server, dir, transcript string)
	within         time.Duration
	waitedOn       string
}

// A builder's shell command holds a check only while it runs: whether it
// passed, failed or was killed, or its hook never came, the next check
// starts at once. A check that did wait says on which command and how long.
func TestACheckAfterABuilderCommandStartsAtOnceHoweverTheCommandEnded(t *testing.T) {
	for _, tt := range []commandCase{
		{name: "a passing command", within: time.Second, before: func(t *testing.T, s *Server, dir, tr string) {
			c := bashCall("toolu_1", "go vet ./...", tr)
			toolHook(t, s, HookPreToolUse, dir, c)
			toolHook(t, s, HookPostToolUse, dir, c)
		}},
		{name: "a failing command", within: time.Second, before: func(t *testing.T, s *Server, dir, tr string) {
			c := bashCall("toolu_1", "grep -r nothing .", tr)
			toolHook(t, s, HookPreToolUse, dir, c)
			toolHook(t, s, HookPostToolUseFailure, dir, failedCall(c, false))
		}},
		{name: "a command killed mid-run", within: time.Second, before: func(t *testing.T, s *Server, dir, tr string) {
			c := bashCall("toolu_1", "go test ./...", tr)
			toolHook(t, s, HookPreToolUse, dir, c)
			toolHook(t, s, HookPostToolUseFailure, dir, failedCall(c, true))
		}},
		{name: "a command whose hook never came", within: 3 * time.Second, before: func(t *testing.T, s *Server, dir, tr string) {
			toolHook(t, s, HookPreToolUse, dir, bashCall("toolu_1", "cd nowhere && go test", tr))
			// The CLI recorded the call's result, so the command is over.
			appendLine(t, tr, `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","is_error":true,"content":"Exit code 1"}]}}`)
		}},
		{name: "two commands at once", within: 2 * time.Second, waitedOn: "go test ./internal/...",
			before: func(t *testing.T, s *Server, dir, tr string) {
				one, two := bashCall("toolu_1", "gofmt -l .", tr), bashCall("toolu_2", "go test ./internal/...", tr)
				toolHook(t, s, HookPreToolUse, dir, one)
				toolHook(t, s, HookPreToolUse, dir, two)
				toolHook(t, s, HookPostToolUse, dir, one)
			},
			during: func(t *testing.T, s *Server, dir, tr string) {
				time.Sleep(500 * time.Millisecond)
				toolHook(t, s, HookPostToolUseFailure, dir, failedCall(bashCall("toolu_2", "go test ./internal/...", tr), false))
			}},
	} {
		t.Run(tt.name, func(t *testing.T) { checkAfterCommand(t, tt) })
	}
}

// checkAfterCommand runs tt's hooks, then a check, and times it.
func checkAfterCommand(t *testing.T, tt commandCase) {
	t.Helper()
	f := newFixture(t)
	dir := baseWorktree(t)
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	appendLine(t, transcript, `{"type":"user","message":{"role":"user","content":"build it"}}`)
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	tt.before(t, s, dir, transcript)
	if tt.during != nil {
		go tt.during(t, s, dir, transcript)
	}
	asked := time.Now()
	var started time.Time
	s.watch(context.Background(), dir, checkoutput.Running{Check: "make lint"}, func() { started = time.Now() })
	if took := started.Sub(asked); took > tt.within {
		t.Errorf("the check started %v after it was asked for, want within %v", took, tt.within)
	}
	waits := f.eventsOf(t, checkoutput.EventWaited)
	if tt.waitedOn == "" {
		if len(waits) != 0 {
			t.Errorf("check_waited events = %+v, want none", waits)
		}
		return
	}
	if len(waits) != 1 || waits[0].Subject != "DEV-1" {
		t.Fatalf("check_waited events = %+v, want one for DEV-1", waits)
	}
	var w checkoutput.Wait
	if err := json.Unmarshal([]byte(waits[0].Body), &w); err != nil {
		t.Fatal(err)
	}
	if w.Check != "make lint" || w.Ticket != "DEV-1" || w.WaitedMS < 400 ||
		len(w.Commands) != 1 || !strings.Contains(w.Commands[0].Command, tt.waitedOn) {
		t.Errorf("wait = %+v, want make lint waiting about 500ms on %q", w, tt.waitedOn)
	}
}

func bashCall(id, line, transcript string) map[string]any {
	return map[string]any{"tool_name": "Bash", "tool_use_id": id, "transcript_path": transcript,
		"tool_input": map[string]string{"command": line}}
}

// failedCall is call as the CLI hands it to PostToolUseFailure.
func failedCall(call map[string]any, interrupt bool) map[string]any {
	out := map[string]any{"error": "Exit code 1", "is_interrupt": interrupt}
	maps.Copy(out, call)
	return out
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: a test's own file.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}
