//go:build integration

package claudecli

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// TestLiveStartAndResume runs the real claude CLI on the operator's own login,
// with the smallest model and two one-word turns, to check that the flags,
// the prompt on stdin, resume and the report block still work as the fake
// assumes. It uses a little plan usage each run.
func TestLiveStartAndResume(t *testing.T) {
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("not run: claude is not on PATH")
	}
	r, err := New(Config{Model: "claude-haiku-4-5-20251001", TimeCap: 2 * time.Minute, UsageMax: 0.99})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	dir := t.TempDir()
	brief := "End your reply with exactly this block and nothing after it:\n" +
		"```afm-report\n{\"status\": \"done\", \"summary\": \"said ok\"}\n```"

	first, err := r.Start(ctx, Request{Dir: dir, Brief: brief, Prompt: "Reply with the word ok."})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if first.SessionID == "" {
		t.Fatal("Start returned no session id")
	}
	if first.Report == nil || first.Report.Status != "done" {
		t.Errorf("Report = %+v, want status done; text was %q", first.Report, first.Text)
	}
	t.Logf("usage seen: %.0f%%", first.Usage*100)
	if first.Tokens.Output == 0 || first.Tokens.CostUSD <= 0 {
		t.Errorf("Tokens = %+v, want output tokens and a cost from the result event", first.Tokens)
	}

	second, err := r.Resume(ctx, Request{Dir: dir, SessionID: first.SessionID, Prompt: "Reply with the word again."})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if second.SessionID != first.SessionID {
		t.Errorf("Resume session = %q, want %q", second.SessionID, first.SessionID)
	}
}

// TestLiveToolCallIsReported checks the real CLI's stream-json carries a tool
// call in the shape the fake's "tools" scenario assumes: one Write call, seen
// as a tool_use event with its file path.
func TestLiveToolCallIsReported(t *testing.T) {
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("not run: claude is not on PATH")
	}
	r, err := New(Config{
		Model: "claude-haiku-4-5-20251001", TimeCap: 2 * time.Minute, UsageMax: 0.99,
		ExtraArgs: []string{"--permission-mode", "acceptEdits", "--allowedTools", "Write"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var events []runtime.Event
	_, err = r.Start(context.Background(), Request{
		Dir: t.TempDir(), Prompt: "Create the file hi.txt containing the word hi, using the Write tool. Then reply done.",
		OnEvent: func(e runtime.Event) { events = append(events, e) },
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	i := slices.IndexFunc(events, func(e runtime.Event) bool { return e.Kind == runtime.EventToolUse })
	if i < 0 || events[i].Tool != "Write" || !strings.Contains(string(events[i].Input), "hi.txt") {
		t.Fatalf("events = %+v, want a Write tool_use naming hi.txt", events)
	}
	if events[0].Kind != runtime.EventSession || events[len(events)-1].Kind != runtime.EventTurnEnd {
		t.Errorf("events = %+v, want the session first and the turn end last", events)
	}
}
