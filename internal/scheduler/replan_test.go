package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const heldWhy = "the architect could not classify it, so a person was asked"

// replanJoiner is a fakeJoiner that also places a held ticket again, as
// the architect would with the note in its brief.
type replanJoiner struct {
	*fakeJoiner
	mu    sync.Mutex
	notes map[string]string
}

func (j *replanJoiner) Replan(ctx context.Context, t tracker.Ticket, dependsOn, open []string, note string) (Joined, error) {
	j.mu.Lock()
	if j.notes == nil {
		j.notes = map[string]string{}
	}
	j.notes[t.Key] = note
	j.mu.Unlock()
	return j.Join(ctx, t, dependsOn, open)
}

func (j *replanJoiner) noteFor(key string) (string, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	n, ok := j.notes[key]
	return n, ok
}

// heldRig is a run whose plan builds DEV-1 and holds DEV-2 for a person,
// as planning does when the architect cannot classify it.
func heldRig(t *testing.T) (*rig, *replanJoiner, *Scheduler) {
	t.Helper()
	r := newRig(t, "DEV-1", "DEV-2")
	j := &replanJoiner{fakeJoiner: newJoiner("DEV-1")}
	p := j.plan()
	p.Hold("DEV-2", heldWhy)
	s := r.planned(t, 2, p)
	s.d.Joiner, s.d.Decisions = j, r.store
	return r, j, s
}

// fileHeldQuestion files the architect's planning question on key, as
// planning does.
func fileHeldQuestion(t *testing.T, r *rig, key string) store.PersonDecision {
	t.Helper()
	d, err := decision.File(context.Background(), r.store, store.PersonDecision{RunID: r.runID, Asker: hub.RoleArchitect,
		Question: "How does " + key + " relate to each shared surface?", Tickets: []string{key}, Hold: []string{key},
		Options: []string{plan.PlanAgainOption, plan.LeaveOutOption}, Recommended: 1, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// dev2Held reports whether the run's plan still holds DEV-2.
func dev2Held(s *Scheduler) bool {
	_, held := s.planNow().Held("DEV-2")
	return held
}

// An answer to the architect's planning question has the architect place
// the held ticket again with the answer in its brief; it is then planned
// and built.
func TestAnAnswerToAPlanningQuestionPlansTheHeldTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, j, s := heldRig(t)
	d := fileHeldQuestion(t, r, "DEV-2")
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "it only consumes the api", "naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	note, asked := j.noteFor("DEV-2")
	if !asked || !strings.Contains(note, "it only consumes the api") {
		t.Fatalf("replan of DEV-2 asked %v with note %q; want the answer in its brief", asked, note)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone || dev2Held(s) {
		t.Errorf("DEV-2 = %q, held in the plan %v; want planned and built", got, dev2Held(s))
	}
	if got, err := r.store.PersonDecisionByID(ctx, d.ID); err != nil || got.AppliedAt.IsZero() {
		t.Errorf("decision = %+v, %v; want it applied", got, err)
	}
}

// askReplan records an operator's afm resume --replan of key.
func askReplan(t *testing.T, r *rig, key string) {
	t.Helper()
	body, err := json.Marshal(ReplanAsked{By: "naresh"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: EventReplanAsked, Subject: key, Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// afm resume --replan on a ticket the plan holds has the architect place
// it again without a person answering, and settles its open question.
func TestResumeReplanPlansAHeldTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, j, s := heldRig(t)
	d := fileHeldQuestion(t, r, "DEV-2")
	askReplan(t, r, "DEV-2")
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, asked := j.noteFor("DEV-2"); !asked {
		t.Fatalf("DEV-2 was not placed again; joiner asked %v", j.askedFor())
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone || dev2Held(s) {
		t.Errorf("DEV-2 = %q, held in the plan %v; want planned and built", got, dev2Held(s))
	}
	if got, err := r.store.PersonDecisionByID(ctx, d.ID); err != nil || got.State != store.PersonDecisionAnswered || got.AppliedAt.IsZero() {
		t.Errorf("decision = %+v, %v; want it answered and applied, out of the inbox", got, err)
	}
}

// afm drop left a ticket in the
// plan's held list, so adding it again did nothing. A drop takes it off
// the held list, and adding it again joins it as any new ticket.
func TestADroppedHeldTicketJoinsWhenAddedAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, j, s := heldRig(t)
	r.builder.hold = true
	d := fileHeldQuestion(t, r, "DEV-2")
	done := runAsync(ctx, s)
	started(t, r)
	waitForTicket(t, r, "DEV-2", StateHeld, "")
	askDrop(t, r, "DEV-2", "not now")
	waitFor(t, "DEV-2 dropped", func() bool { return r.ticket(t, "DEV-2").State == StateDropped })
	if got, err := r.store.PersonDecisionByID(ctx, d.ID); err != nil || got.State != store.PersonDecisionAnswered {
		t.Errorf("decision = %+v, %v; want it closed once its ticket left the plan", got, err)
	}
	addByHand(t, r, "DEV-2")
	waitFor(t, "DEV-2 to join", func() bool { return joinedEvents(t, r)["DEV-2"] != "" })
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !slices.Contains(j.askedFor(), "DEV-2") || r.ticket(t, "DEV-2").State != StateDone {
		t.Errorf("DEV-2 = %q, joiner asked %v; want it joined and built", r.ticket(t, "DEV-2").State, j.askedFor())
	}
}

// A ticket already in the run that is added again and cannot join says
// why, as one new to the run does.
func TestARefusedReAddOfATicketInTheRunSaysWhy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, j, s := heldRig(t)
	r.builder.hold = true
	done := runAsync(ctx, s)
	started(t, r)
	waitForTicket(t, r, "DEV-2", StateHeld, "")
	addByHand(t, r, "DEV-2")
	want := NotJoiningWaits("naresh", "its plan holds it: "+heldWhy+"; answer its question, or have the architect place it again with afm resume --replan DEV-2")
	waitForTicket(t, r, "DEV-2", StateQueued, want)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(j.askedFor()) != 0 {
		t.Errorf("joiner asked %v, want none", j.askedFor())
	}
}
