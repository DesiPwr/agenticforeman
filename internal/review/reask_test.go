package review

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

const noBlock = "Looks fine to me."

func TestUnreadableReviewIsAskedForAgain(t *testing.T) {
	tests := []struct{ name, reply, why string }{
		{"no block", noBlock, "no valid afm-review block"},
		{"block not closed", "```afm-review\n{\"findings\": []}", "block not closed"},
		{"not JSON", reviewBlock(`{"findings": [`), "unexpected end of JSON"},
		{"no findings list", reviewBlock(`{}`), "no findings list"},
		{"unknown severity", reviewBlock(`{"findings": [{"severity": "bad"}]}`), `severity "bad"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agents := &fakeAgents{t: t, reviews: []string{tt.reply, clean}}
			out, err := gate(t, agents, passing()).Run(context.Background(), in(t))
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if !out.Passed || len(agents.resumes) != 0 {
				t.Errorf("outcome = %+v after %d builder resumes, want a pass with none", out, len(agents.resumes))
			}
			if len(agents.starts) != 1 || len(agents.reasks) != 1 {
				t.Fatalf("starts = %d, re-asks = %d, want 1 and 1", len(agents.starts), len(agents.reasks))
			}
			assertReAsk(t, agents.starts[0], agents.reasks[0], tt.why)
		})
	}
}

// assertReAsk expects again to resume the first reviewer's session and say
// why its reply could not be read.
func assertReAsk(t *testing.T, first, again runtime.Request, why string) {
	t.Helper()
	if again.SessionID != "rev" || again.Agent != first.Agent || again.Brief != first.Brief {
		t.Errorf("re-ask = %+v, want the same reviewer's session", again)
	}
	if !strings.Contains(again.Prompt, why) || !strings.Contains(again.Prompt, reviewFence) {
		t.Errorf("re-ask prompt does not say what was missing:\n%s", again.Prompt)
	}
}

func TestValidBlockAfterUnreadableOneIsUsed(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{noBlock, noBlock, mustFix, clean}}
	out, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || out.Rounds != 1 {
		t.Errorf("outcome = %+v, want a pass after one fix round", out)
	}
	if len(agents.resumes) != 1 || !strings.Contains(agents.resumes[0].Prompt, "nil map write") {
		t.Errorf("builder resumes = %+v, want the re-asked reply's finding", agents.resumes)
	}
}

func TestUnreadableRepliesHoldAfterTheBound(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{noBlock, noBlock, noBlock, noBlock}}
	_, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if !errors.Is(err, ErrNoReview) {
		t.Fatalf("err = %v, want ErrNoReview", err)
	}
	if !strings.Contains(err.Error(), "4 unreadable replies") {
		t.Errorf("err = %v, want it to say how many replies were unreadable", err)
	}
	if len(agents.starts) != 1 || len(agents.reasks) != 3 {
		t.Errorf("starts = %d, re-asks = %d, want 1 and 3", len(agents.starts), len(agents.reasks))
	}
}

func TestTheReAskBoundIsPerRound(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{noBlock, noBlock, noBlock, mustFix, noBlock, noBlock, noBlock, clean}}
	out, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v; want a pass", out, err)
	}
}

// sessionless gives reviewer starts no session to resume.
type sessionless struct{ *fakeAgents }

func (s sessionless) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	res, err := s.fakeAgents.Start(ctx, req)
	if res.SessionID == "rev" {
		res.SessionID = ""
	}
	return res, err
}

func TestUnreadableReviewWithNoSessionIsStartedAgain(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{noBlock, clean}}
	g, err := New(sessionless{agents}, Config{Checks: passing(), MaxRounds: 2, CheckTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	out, err := g.Run(context.Background(), in(t))
	if err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v; want a pass", out, err)
	}
	if len(agents.starts) != 2 || len(agents.reasks) != 0 {
		t.Fatalf("starts = %d, re-asks = %d, want 2 and 0", len(agents.starts), len(agents.reasks))
	}
	p := agents.starts[1].Prompt
	if !strings.HasPrefix(p, agents.starts[0].Prompt) || !strings.Contains(p, "no valid afm-review block") {
		t.Errorf("second prompt = %q, want the first one and what was missing", p)
	}
}

// A check the first reply says did not run still holds the ticket when the
// re-asked reply leaves it out.
func TestGateSkillKeepsWhatAnUnreadableReplySaidDidNotRun(t *testing.T) {
	first := "BRANCH-REVIEW: OK\nI could not run the database migration."
	second := reviewBlock(`{"marker": "BRANCH-REVIEW: OK", "findings": []}`)
	agents := &fakeAgents{t: t, reviews: []string{first, second}}
	var events []Recorded
	out, err := skillGate(t, agents, "team-review:branch-review", &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || !strings.Contains(out.Incomplete, "database migration") {
		t.Errorf("outcome = %+v, want it held on what did not run", out)
	}
}

// hangingResume never answers a resume until its context ends.
type hangingResume struct{ *fakeAgents }

func (hangingResume) Resume(ctx context.Context, _ runtime.Request) (runtime.Result, error) {
	<-ctx.Done()
	return runtime.Result{}, fmt.Errorf("resume: %w", ctx.Err())
}

func TestGateTimeCapCoversReAsks(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{noBlock}}
	g, err := New(hangingResume{agents}, Config{Checks: passing(), MaxRounds: 2, CheckTimeout: 10 * time.Second,
		GateSkill: "team-review:branch-review", GateBase: "main", GateTimeCap: 500 * time.Millisecond})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	out, err := g.Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || !strings.Contains(out.Incomplete, "time cap") {
		t.Errorf("outcome = %+v, want it held on the time cap", out)
	}
}
