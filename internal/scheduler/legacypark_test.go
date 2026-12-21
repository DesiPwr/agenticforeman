package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// parkedBeforeRecording records, as an older afm did, the answer to a
// decision holding DEV-1 whose chosen option is option: applied, with DEV-1
// resumed by it, as an older afm left it. The
// ticket is left in state, resumed or, when the tracker could not be
// moved, still held. It returns the decision.
func parkedBeforeRecording(t *testing.T, r *rig, option, state string) store.PersonDecision {
	t.Helper()
	ctx := context.Background()
	d, err := decision.File(ctx, r.store, store.PersonDecision{RunID: r.runID, Asker: "architect",
		Question: "Build DEV-1 now?", Tickets: []string{"DEV-1"}, Hold: []string{"DEV-1"},
		Options: []string{option, "Build it now"}, Recommended: 1, Reason: "its input file does not exist yet"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := r.store.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.RequestResume(ctx, store.Resume{RunID: r.runID, TicketKey: "DEV-1", By: "Naresh",
		Reason: fmt.Sprintf(reasonHeldForDecision+"%d: %s", d.ID, d.Question), Note: "A person answered a decision"}); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(appliedBody{Decision: d.ID, Ticket: "DEV-1", By: "Naresh", Step: StepResumed, Detail: "Resumes with the decision."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.AppendEvent(ctx, store.Event{RunID: r.runID, Kind: EventDecisionApplied, Subject: "DEV-1", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
	waits := WaitResumeApplied
	if state == StateHeld {
		waits = ""
	}
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: state, Waits: waits, Branch: "afm/dev-1", PR: 100, Attempts: 1}, "")
	return d
}

// A ticket an answered decision parked out of the run
// before afm recorded parks stays out when the run is continued: it is
// parked with the decision's number, as a recorded park does, not queued. An
// answer that does not park it, or a person naming the ticket since, puts
// it back as before.
func TestAParkRecordedByAnOlderAfmKeepsTheTicketOut(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		option string
		state  string
		named  bool
		out    bool
	}{
		{name: "parked, resumed", option: "Park DEV-1 out of this run until the file exists", state: StateResumed, out: true},
		{name: "parked, still held", option: "Leave it out of the run for now", state: StateHeld, out: true},
		{name: "an answer that does not park it", option: "Drop the retry", state: StateResumed},
		{name: "parked, then named by a person", option: "Park DEV-1 out of this run", state: StateResumed, named: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := heldWithPR(t)
			d := parkedBeforeRecording(t, r, tt.option, tt.state)
			if tt.named {
				addByHand(t, r, "DEV-1")
			}
			s := r.scheduler(t, 1)
			s.d.Decisions = r.store
			planned(s, "DEV-1", "DEV-2")
			l := newLoop()
			s.carryOn(context.Background(), l)

			if _, continuing := l.continuing["DEV-1"]; !tt.out && !continuing {
				t.Errorf("DEV-1 continuing = false, %+v; want it built again", r.ticket(t, "DEV-1"))
			}
			if tt.out {
				keptParked(t, r, s, l, d.ID)
			}
		})
	}
}

// keptParked checks that continuing the run with s, into l, kept DEV-1
// out of it, parked by decision id, and that naming it afterwards brings
// it back as any parked ticket.
func keptParked(t *testing.T, r *rig, s *Scheduler, l *loop, id int64) {
	t.Helper()
	if _, continuing := l.continuing["DEV-1"]; continuing || !l.seen["DEV-1"] {
		t.Errorf("DEV-1 continuing = %v, seen = %v; want it kept out of the run", continuing, l.seen["DEV-1"])
	}
	tk := r.ticket(t, "DEV-1")
	if !Parked(tk) || tk.Waits != ParkedWaits(id, r.runID, "DEV-1") || tk.PR != 100 || tk.Branch != "afm/dev-1" {
		t.Errorf("DEV-1 = %+v, want held, parked by decision %d, keeping its work", tk, id)
	}
	if steps := r.applySteps(t, "DEV-1"); steps[StepParked].Decision != id {
		t.Errorf("DEV-1 steps = %+v, want it parked by decision %d", steps, id)
	}
	addByHand(t, r, "DEV-1")
	l = newLoop()
	s.carryOn(context.Background(), l)
	if _, ok := l.continuing["DEV-1"]; !ok {
		t.Error("DEV-1 named after it was parked is not built again")
	}
}
