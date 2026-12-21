package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// heldAfterStall records DEV-31 held after a stall of reason and hold
// kind, labelled as afm labels it, with pull request pr (0 for none).
func heldAfterStall(t *testing.T, f *backendFixture, kind, reason string, pr int) {
	t.Helper()
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-31", State: scheduler.StateHeld, Branch: "afm/dev-31", PR: pr}); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"reason": reason, "kind": kind, "pr": pr, "label": scheduler.ClassifyStall(kind, reason)})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []store.Event{
		{RunID: f.run.ID, Kind: scheduler.EventStalled, Subject: "DEV-31", Body: string(body)},
		{RunID: f.run.ID, Kind: scheduler.EventStallHeld, Subject: "DEV-31", Body: `{"decision":"CI stayed red"}`},
	} {
		if _, err := f.st.AppendEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	f.prs.set(func(p *fakePRs) {
		p.pulls[10] = github.Pull{Number: 10, State: github.Open, HeadSHA: "h10", URL: "u10"}
	})
}

func ticketState(t *testing.T, f *backendFixture) string {
	t.Helper()
	tk, err := f.st.GetTicket(context.Background(), f.run.ID, "DEV-31")
	if err != nil {
		t.Fatal(err)
	}
	return tk.State
}

const sonarRed = "CI stayed red: SonarCloud Code Analysis failed: the quality gate could not be read"

// A setup stall is labelled with what to fix and who owns it, and its
// ticket builds again by itself once the check that held it passes again;
// a code stall is not retried that way.
func TestASetupStallIsRetriedOnceItsCheckPassesAgain(t *testing.T) {
	t.Parallel()
	f, _ := resumeFixture(t)
	ctx := context.Background()
	heldAfterStall(t, f, scheduler.HoldCI, sonarRed, 10)

	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-31")
	if err != nil {
		t.Fatal(err)
	}
	if tk.StallClass != scheduler.StallSetup || !strings.Contains(tk.StallCause, "Sonar") || tk.StallOwner == "" || tk.StallFix == "" {
		t.Errorf("ticket = %+v, want a setup stall naming the fix and its owner", tk)
	}

	f.prs.set(func(p *fakePRs) {
		p.checks = map[string]github.Checks{"h10": {Total: 2, Failing: []string{"SonarCloud"}}}
	})
	f.b.retrySetupStalls(ctx)
	if got := ticketState(t, f); got != scheduler.StateHeld {
		t.Fatalf("DEV-31 = %s while Sonar still fails, want held", got)
	}

	f.prs.set(func(p *fakePRs) { p.checks = nil })
	f.b.retrySetupStalls(ctx)
	if got := ticketState(t, f); got != scheduler.StateResumed {
		t.Fatalf("DEV-31 = %s once its checks pass, want resumed", got)
	}
	evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "DEV-31", EventResumeAsked)
	if err != nil || len(evs) != 1 || !strings.Contains(evs[0].Body, "pass again") {
		t.Errorf("resume events = %+v, %v; want one saying its checks pass again", evs, err)
	}
	f.b.retrySetupStalls(ctx)
	if evs, _ := f.st.ListSubjectEvents(ctx, f.run.ID, "DEV-31", EventResumeAsked); len(evs) != 1 {
		t.Errorf("resume events after another sweep = %d, want still one", len(evs))
	}
}

// A setup stall that was not CI staying red, such as Docker being out of
// reach, says nothing by its pull request's green checks: afm does not
// resume it, or it would stall again while the cause persists; the
// operator marks it fixed.
func TestASetupStallWhoseChecksWereNotRedIsNotRetriedByThem(t *testing.T) {
	t.Parallel()
	f, _ := resumeFixture(t)
	heldAfterStall(t, f, scheduler.HoldDocker, "docker: cannot connect to the daemon", 10)
	f.b.retrySetupStalls(context.Background())
	if got := ticketState(t, f); got != scheduler.StateHeld {
		t.Errorf("DEV-31 = %s with Docker still down and its checks green, want held", got)
	}
}

// A ticket held for something else since its setup stall stays held when
// the checks pass: the operator held it, a decision holds it, or it waits
// on a ticket request.
func TestASetupStallHeldSinceForAnotherReasonIsNotRetried(t *testing.T) {
	t.Parallel()
	for name, since := range map[string]func(t *testing.T, f *backendFixture){
		"held by the operator": func(t *testing.T, f *backendFixture) {
			t.Helper()
			if _, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: scheduler.EventHeldByOperator,
				Subject: "DEV-31", Body: `{"by":"ana","reason":"wait for the vendor"}`}); err != nil {
				t.Fatal(err)
			}
		},
		"held by a decision": func(t *testing.T, f *backendFixture) {
			t.Helper()
			if _, err := f.st.FilePersonDecision(context.Background(), store.PersonDecision{RunID: f.run.ID, Asker: "architect",
				Question: "Keep the old route?", Tickets: []string{"DEV-31"}, Hold: []string{"DEV-31"},
				Options: []string{"Keep it", "Drop it"}, Recommended: 1, Reason: "clients use it"}); err != nil {
				t.Fatal(err)
			}
		},
		"waiting on a request": func(t *testing.T, f *backendFixture) {
			t.Helper()
			if err := f.st.SetTicketWaits(context.Background(), f.run.ID, "DEV-31", "waiting for your decision 4"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := resumeFixture(t)
			heldAfterStall(t, f, scheduler.HoldCI, sonarRed, 10)
			since(t, f)
			f.b.retrySetupStalls(context.Background())
			if got := ticketState(t, f); got != scheduler.StateHeld {
				t.Errorf("DEV-31 = %s, want it left held", got)
			}
		})
	}
}

func TestACodeStallIsNotRetriedByItself(t *testing.T) {
	t.Parallel()
	f, _ := resumeFixture(t)
	heldAfterStall(t, f, scheduler.HoldReview, "reviewers still asked for changes: the handler leaks a file", 10)
	f.b.retrySetupStalls(context.Background())
	if got := ticketState(t, f); got != scheduler.StateHeld {
		t.Errorf("DEV-31 = %s, want a code stall left held for a person", got)
	}
}

// The operator marking a setup stall fixed builds the ticket again; a
// code stall is refused, as fixing setup would not unblock it.
func TestTheOperatorMarksASetupStallFixed(t *testing.T) {
	t.Parallel()
	f, _ := resumeFixture(t)
	ctx := context.Background()
	heldAfterStall(t, f, scheduler.HoldStack, "prepare: the stack would not come up: postgres exited", 0)
	res, err := f.b.MarkSetupFixed(ctx, api.Latest, "DEV-31", "ana")
	if err != nil || res.By != "ana" || !strings.Contains(res.Note, "fixed") {
		t.Fatalf("MarkSetupFixed = %+v, %v; want ana's resume", res, err)
	}
	if got := ticketState(t, f); got != scheduler.StateResumed {
		t.Errorf("DEV-31 = %s, want resumed", got)
	}

	g, _ := resumeFixture(t)
	heldAfterStall(t, g, scheduler.HoldReview, "reviewers still asked for changes", 0)
	if _, err := g.b.MarkSetupFixed(ctx, api.Latest, "DEV-31", "ana"); !errors.Is(err, api.ErrConflict) {
		t.Errorf("marking a code stall fixed: err = %v, want ErrConflict", err)
	}
}
