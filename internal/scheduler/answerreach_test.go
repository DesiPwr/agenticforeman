package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ciLogsNote is a person's note on a decision, which the builder that asked
// for it never saw.
const ciLogsNote = "read the CI log sections with pr_section"

// fileBuilderQuestion files a decision holding key, as the architect does
// when it passes the builder's question to a person.
func fileBuilderQuestion(t *testing.T, r *rig, key string) store.PersonDecision {
	t.Helper()
	d, err := decision.File(context.Background(), r.store, store.PersonDecision{RunID: r.runID, Asker: "architect",
		Question: "Which CI log sections may " + key + " read?", Tickets: []string{key}, Hold: []string{key},
		Options: []string{"The failing step's", "None"}, Recommended: 1, Reason: "it needs them to fix CI"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func answerWithNote(t *testing.T, r *rig, id int64) {
	t.Helper()
	if _, err := decision.Answer(context.Background(), r.store, id, "1", ciLogsNote, "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
}

// inboxOf is what key's builder's next inbox call returns.
func inboxOf(t *testing.T, r *rig, key string) string {
	t.Helper()
	srv, err := hub.New(r.store, hub.Identity{RunID: r.runID, Role: hub.RoleBuilder, Agent: hub.BuilderName(key), Ticket: key})
	if err != nil {
		t.Fatal(err)
	}
	res := srv.Call(context.Background(), "inbox", json.RawMessage(`{}`))
	if res.IsError {
		t.Fatal(res.Text())
	}
	return res.Text()
}

// A builder is still running when the person
// answers the decision its question became. The answer and the note reach
// its inbox, and the step says so.
func TestAnAnswerReachesTheRunningBuildersInbox(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-382")
	r.builder.hold = true
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Reason: "as chosen"}})
	s.d.Decisions = r.store
	done := runAsync(ctx, s)
	if got := started(t, r); got != "DEV-382" {
		t.Fatalf("started %s, want DEV-382", got)
	}
	d := fileBuilderQuestion(t, r, "DEV-382")
	answerWithNote(t, r, d.ID)
	waitFor(t, "the decision applied", func() bool {
		got, err := r.store.PersonDecisionByID(ctx, d.ID)
		return err == nil && !got.AppliedAt.IsZero()
	})

	got := inboxOf(t, r, "DEV-382")
	if !strings.Contains(got, fmt.Sprintf("decision %d", d.ID)) || !strings.Contains(got, ciLogsNote) {
		t.Errorf("inbox = %s, want decision %d's answer and its note", got, d.ID)
	}
	steps := r.applySteps(t, "DEV-382")
	if b, ok := steps[StepDelivered]; !ok || !strings.Contains(b.Detail, "running builder") {
		t.Errorf("steps = %+v, want one saying the answer went to the running builder", steps)
	}
	if _, ok := steps[StepResumed]; ok {
		t.Errorf("steps = %+v, want no resume for a builder still running", steps)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	cs := r.tracker.commentsOn("DEV-382")
	if !slices.ContainsFunc(cs, func(c string) bool { return strings.HasPrefix(c, "Applied:") && strings.Contains(c, ciLogsNote) }) {
		t.Errorf("comments = %q, want the answer and note recorded on the ticket", cs)
	}
}

// A decision answered when its ticket's builder is not running starts the
// next builder with it, and the step says the next builder gets it.
func TestAnAnswerAfterTheBuilderEndedStartsTheNextBuilder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-382")
	d := fileBuilderQuestion(t, r, "DEV-382")
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Reason: "as chosen"}})
	s.d.Decisions = r.store
	done := runAsync(ctx, s)
	waitForTicket(t, r, "DEV-382", StateQueued, decision.Waits(d))
	answerWithNote(t, r, d.ID)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}

	r.builder.mu.Lock()
	starts := slices.Clone(r.builder.starts)
	r.builder.mu.Unlock()
	if len(starts) != 1 || !strings.Contains(starts[0].Brief, ciLogsNote) {
		t.Errorf("starts = %d, want one builder started with the note", len(starts))
	}
	steps := r.applySteps(t, "DEV-382")
	if b, ok := steps[StepResumed]; !ok || !strings.Contains(b.Detail, "next builder") {
		t.Errorf("steps = %+v, want one saying the next builder gets the answer", steps)
	}
	if _, ok := steps[StepDelivered]; ok {
		t.Errorf("steps = %+v, want nothing delivered: no builder was running", steps)
	}
}

// applyGated is an architect that accounts for an answer only once its gate
// closes, so an answer can wait while the builder reports.
type applyGated struct {
	*fakeArchitect
	gate <-chan struct{}
}

func (g applyGated) DecideApply(ctx context.Context, in plan.Apply) (plan.Applied, error) {
	select {
	case <-g.gate:
	case <-ctx.Done():
		return plan.Applied{}, fmt.Errorf("gated architect: %w", ctx.Err())
	}
	return g.fakeArchitect.DecideApply(ctx, in)
}

// A builder that reports blocked while the answer to its own question
// waits is not stalled: afm gives it the answer and it goes on.
func TestABlockedReportWithAWaitingAnswerIsNotAStall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-382")
	r.builder.hold = true
	r.builder.scripts["DEV-382"] = []turn{{text: blockedReport}, {text: doneReport}}
	gate := make(chan struct{})
	fa := &fakeArchitect{apply: plan.Applied{Reason: "as chosen"}}
	s := r.brokered(t, 1, fa)
	s.d.Architect = applyGated{fa, gate}
	s.d.Decisions = r.store
	done := runAsync(ctx, s)
	if got := started(t, r); got != "DEV-382" {
		t.Fatalf("started %s, want DEV-382", got)
	}
	d := fileBuilderQuestion(t, r, "DEV-382")
	answerWithNote(t, r, d.ID)
	close(r.builder.release)
	waitFor(t, "DEV-382 resumed", func() bool { return len(r.resumes()) > 0 })
	close(gate)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if p := r.resumes(); !strings.Contains(p[0], ciLogsNote) || !strings.Contains(p[0], fmt.Sprintf("decision %d", d.ID)) {
		t.Errorf("first resume = %q, want the answer and its note", p[0])
	}
	if tk := r.ticket(t, "DEV-382"); tk.State != StateDone {
		t.Errorf("DEV-382 = %q, want done: a blocked report with a waiting answer is not a stall", tk.State)
	}
	if cs := r.tracker.commentsOn("DEV-382"); slices.ContainsFunc(cs, func(c string) bool { return strings.Contains(c, "the store has no query") }) {
		t.Errorf("comments = %q, want no stall for the blocked report", cs)
	}
}
