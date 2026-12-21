package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// heldBefore records DEV-1 as held in an earlier run, with a person's
// request to resume it, as POST /tickets/{key}/resume leaves it.
func heldBefore(t *testing.T, r *rig, session string) store.Resume {
	t.Helper()
	ctx := context.Background()
	held, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "finished"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.store.RequestResume(ctx, store.Resume{RunID: held.ID, TicketKey: "DEV-1", By: "ana",
		Note: "the flaky test is fixed on main; rebase and push", Reason: "CI still failing after fix rounds",
		Session: session, Ref: "refs/afm/recovery/dev-1/7"})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func resumedEvent(t *testing.T, r *rig) resumeBody {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventResumed)
	if err != nil || len(evs) != 1 {
		t.Fatalf("resumed events = %v, %v; want one", evs, err)
	}
	var b resumeBody
	if err := json.Unmarshal([]byte(evs[0].Body), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestResumeContinuesTheSameSessionInTheKeptWorktree(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.sandboxes.kept = true
	heldBefore(t, r, "sess-old")
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 0 {
		t.Errorf("%d new builders started, want the old session resumed", len(r.builder.starts))
	}
	if len(r.builder.resumes) == 0 {
		t.Fatal("no session was resumed")
	}
	first := r.builder.resumes[0]
	if first.SessionID != "sess-old" {
		t.Errorf("resumed session %q, want sess-old", first.SessionID)
	}
	for _, want := range []string{"the flaky test is fixed on main", "CI still failing after fix rounds", "ana"} {
		if !strings.Contains(first.Prompt, want) {
			t.Errorf("first prompt lacks %q:\n%s", want, first.Prompt)
		}
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
		t.Errorf("DEV-1 = %s, want done", tk.State)
	}
	if b := resumedEvent(t, r); b.By != "ana" || b.Session != "sess-old" || b.Note == "" {
		t.Errorf("resumed event = %+v, want ana's note into sess-old", b)
	}
}

func TestResumeStartsANewBuilderFromTheRecoveryRef(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		kept    bool
		session string
	}{
		{"worktree gone", false, "sess-old"},
		{"no session", true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkNewBuilder(t, tt.kept, tt.session) })
	}
}

// checkNewBuilder resumes DEV-1 with a worktree kept or not and a session
// or none, and checks a new builder started with the note in its brief.
func checkNewBuilder(t *testing.T, kept bool, session string) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.sandboxes.kept = kept
	heldBefore(t, r, session)
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 {
		t.Fatalf("%d builders started, want one new builder", len(r.builder.starts))
	}
	for _, req := range r.builder.resumes {
		if req.SessionID == "sess-old" {
			t.Error("the old session was resumed without its worktree")
		}
	}
	brief := r.builder.starts[0].Brief
	for _, want := range []string{"the flaky test is fixed on main", "CI still failing after fix rounds", "refs/afm/recovery/dev-1/7"} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
	if b := resumedEvent(t, r); b.Session != "" || b.By != "ana" {
		t.Errorf("resumed event = %+v, want ana's resume into a new builder", b)
	}
}

func TestATicketWithNoResumeBuildsAsBefore(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 || strings.Contains(r.builder.starts[0].Brief, "resumed") {
		t.Errorf("starts = %+v, want one plain build", r.builder.starts)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventResumed)
	if err != nil || len(evs) != 0 {
		t.Errorf("resumed events = %v, %v; want none", evs, err)
	}
}
