package scheduler

import (
	"context"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// afm once started a builder on a merged ticket and
// moved it from Done back to In Progress. The run never moves a ticket the
// tracker has in a done state: a move to an open state is refused, and one
// to a done state, such as Done to the after-merge Ready for QA, writes
// nothing, as the ticket is done already. An open ticket moves.
func TestTheRunNeverMovesATicketOutOfADoneState(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	s := r.scheduler(t, 1)
	s.cfg.DoneState = afterMerge
	r.tracker.state["DEV-1"] = "Done"
	r.tracker.state["DEV-2"] = afterMerge
	r.tracker.state["DEV-3"] = "In Review"
	ctx := context.Background()

	for _, key := range []string{"DEV-1", "DEV-2"} {
		for _, to := range []string{"In Progress", "Todo"} {
			if err := s.moveTo(ctx, key, to); !errors.Is(err, ErrTicketDone) {
				t.Errorf("move %s to %s = %v, want ErrTicketDone", key, to, err)
			}
		}
	}
	for key, to := range map[string]string{"DEV-1": afterMerge, "DEV-2": "Done"} {
		if err := s.moveTo(ctx, key, to); err != nil {
			t.Errorf("move %s to %s = %v, want nil: it is done already", key, to, err)
		}
	}
	if st := r.tracker.stateOf("DEV-1"); st != "Done" {
		t.Errorf("DEV-1 = %s, want Done", st)
	}
	if st := r.tracker.stateOf("DEV-2"); st != afterMerge {
		t.Errorf("DEV-2 = %s, want %s", st, afterMerge)
	}
	if err := s.moveTo(ctx, "DEV-3", "Todo"); err != nil || r.tracker.stateOf("DEV-3") != "Todo" {
		t.Errorf("move DEV-3 to Todo = %v, now %s; want moved", err, r.tracker.stateOf("DEV-3"))
	}
}

// A question a person already closed as Done is not moved to the pack's
// done state when afm applies its answer (closeQuestion).
func TestClosingAQuestionAlreadyDoneLeavesIt(t *testing.T) {
	t.Parallel()
	r := newRig(t, "Q-1")
	s := r.scheduler(t, 1)
	s.cfg.DoneState = afterMerge
	r.tracker.state["Q-1"] = "Done"
	s.closeQuestion(context.Background(), store.PersonDecision{TrackerKey: "Q-1", Answer: 1, Options: []string{"Yes"}, AnsweredBy: "ann"}, "DEV-9", "DEV-9")
	if st := r.tracker.stateOf("Q-1"); st != "Done" {
		t.Errorf("Q-1 = %s, want Done: afm moved a closed question", st)
	}
}

// A build that would start on a ticket the tracker has done does not move
// it back: the start fails on the tracker.
func TestABuildOfADoneTicketLeavesItDone(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	r.tracker.state["DEV-1"] = "Done"
	j := &job{s: s, t: readyTicket("DEV-1")}
	if _, err := j.steps(context.Background()); !errors.Is(err, ErrTicketDone) {
		t.Errorf("steps = %v, want ErrTicketDone", err)
	}
	if st := r.tracker.stateOf("DEV-1"); st != "Done" {
		t.Errorf("DEV-1 = %s, want Done", st)
	}
}
