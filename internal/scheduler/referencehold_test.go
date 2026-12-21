package scheduler

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// uncopiedWhy is a hold a plan kept, saved before reference
// holds were marked, so it is told by its reason alone.
const uncopiedWhy = "afm could not copy its reference repo: reference repo acme/shared at 6f7328d87c: the clone has no such ref"

// referenceRig is r's run, whose plan builds DEV-1 and holds DEV-2 with h.
func referenceRig(t *testing.T, r *rig, h plan.HeldTicket, a *fakeArchitect) (*replanJoiner, *Scheduler) {
	t.Helper()
	j := &replanJoiner{fakeJoiner: newJoiner("DEV-1")}
	p := j.plan()
	p.HeldTickets = append(p.HeldTickets, h)
	s := r.planned(t, 2, p)
	if a != nil {
		s = r.brokered(t, 2, a)
		s.d.Plan = p
	}
	s.d.Joiner, s.d.Decisions = j, r.store
	return j, s
}

// saveTicket saves key in the rig's run in state.
func saveTicket(t *testing.T, r *rig, key, state string) {
	t.Helper()
	if err := r.store.SaveTicket(context.Background(), store.Ticket{RunID: r.runID, Key: key, State: state}); err != nil {
		t.Fatal(err)
	}
}

// Afm resume --confirm, once git fetch brought
// the missing commit into the clone, logged "resumed by a person; listed
// again" and then held it a second later with its old reason. A resumed
// ticket the plan holds on the reference check is placed again, so the
// check runs again, and it is built once the check passes.
func TestAResumedTicketHeldOnAReferenceRepoIsCheckedAgain(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	j, s := referenceRig(t, r, plan.HeldTicket{Key: "DEV-2", Reason: uncopiedWhy}, nil)
	saveTicket(t, r, "DEV-2", StateResumed)
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !slices.Contains(j.askedFor(), "DEV-2") {
		t.Fatalf("DEV-2 was not placed again; joiner asked %v", j.askedFor())
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone || dev2Held(s) {
		t.Errorf("DEV-2 = %q, held in the plan %v; want its reference check run again and it built", got, dev2Held(s))
	}
}

// A decision asked how its builder gets a repo
// the pack does not list, and was answered "Build without it", but the
// next start held it again naming that decision. Applying the answer places
// it again, so it starts without that repo and is not held on it again.
func TestABuildWithoutItAnswerStartsATicketHeldOnAnUnlistedRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := &fakeArchitect{apply: plan.Applied{Reason: "its criteria do not need acme/shared"}}
	r := newRig(t, "DEV-1", "DEV-2")
	q, err := decision.File(ctx, r.store, store.PersonDecision{RunID: r.runID, Asker: hub.RoleArchitect, Kind: store.PersonDecisionOperator,
		Question: "DEV-2 reads acme/shared at 7b6ae48, which the pack does not list as a reference repo. How should its builder get it?",
		Tickets:  []string{"DEV-2"}, Hold: []string{"DEV-2"},
		Options:     []string{"Add it to the pack's [[reference]] repos, then answer", "Build without it: the ticket's criteria do not need it"},
		Recommended: 1, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}
	j, s := referenceRig(t, r, plan.HeldTicket{Key: "DEV-2", Reference: true, Reason: fmt.Sprintf(
		"it reads acme/shared at 7b6ae48, which the pack does not list as a reference repo, so a person was asked (decision %d)", q.ID)}, a)
	saveTicket(t, r, "DEV-2", StateHeld)
	if _, err := decision.Answer(ctx, r.store, q.ID, "2", "a quoted example; no reference repo is needed", "naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !slices.Contains(j.askedFor(), "DEV-2") {
		t.Fatalf("DEV-2 was not placed again; joiner asked %v", j.askedFor())
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone || dev2Held(s) {
		t.Errorf("DEV-2 = %q, held in the plan %v; want it built without the repo", got, dev2Held(s))
	}
}

// A resumed ticket the plan holds for any other reason is held as before:
// only the reference check is run again; afm resume --replan places others.
func TestAResumedTicketHeldForAnotherReasonStaysHeld(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	j, s := referenceRig(t, r, plan.HeldTicket{Key: "DEV-2", Reason: heldWhy}, nil)
	saveTicket(t, r, "DEV-2", StateResumed)
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if slices.Contains(j.askedFor(), "DEV-2") {
		t.Error("DEV-2 was placed again, want it held")
	}
	if got := r.ticket(t, "DEV-2").State; got != StateHeld || !dev2Held(s) {
		t.Errorf("DEV-2 = %q, held in the plan %v; want it held", got, dev2Held(s))
	}
}
