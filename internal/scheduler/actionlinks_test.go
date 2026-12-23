package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// actionRig is XY-4076, with criteria desc, held on a decision whose first
// option carries act, and the scheduler that applies it.
func actionRig(t *testing.T, desc string, act store.TrackerAction) (*rig, *actionTracker, *Scheduler, int64) {
	t.Helper()
	r := newRig(t)
	r.tracker.add(tracker.Ticket{ID: "id-XY-4076", Key: "XY-4076", Title: "Exports", Description: desc})
	at := &actionTracker{criteriaTracker: newCriteriaTracker(r.tracker, map[string]string{"XY-4076": desc, "XY-4077": dstDesc})}
	act.Option = 1
	tickets := []string{"XY-4076"}
	if act.To != "" {
		tickets = append(tickets, act.To)
	}
	d, err := decision.File(context.Background(), r.store, store.PersonDecision{
		RunID: r.runID, Asker: "architect", Question: "Move the export off XY-4076?",
		Tickets: tickets, Hold: []string{"XY-4076"},
		Options: []string{"Move it", "Keep it"}, Recommended: 1, Reason: "it is its own work",
		Actions: []store.TrackerAction{act},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Reason: "as chosen"}})
	s.d.Tracker, s.d.Decisions = at, r.store
	return r, at, s, d.ID
}

// applyWith answers decision id with option 1 and note, and reports whether
// its tracker changes were made.
func applyWith(t *testing.T, r *rig, s *Scheduler, id int64, note string) bool {
	t.Helper()
	ctx := context.Background()
	if _, err := decision.Answer(ctx, r.store, id, "1", note, "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	_, ok, err := s.nextApply(ctx, newLoop())
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func applyErrorOf(t *testing.T, r *rig, id int64) string {
	t.Helper()
	d, err := r.store.PersonDecisionByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d.ApplyError
}

func TestADecisionActionMovesALinkedCriterion(t *testing.T) {
	t.Parallel()
	const marked = "The **export** keeps `acme_id`"
	desc := linkedDesc + "* " + marked + "\n"
	quotes := []string{quotedPlain, "The export keeps acme_id"}
	want := []string{linkedCriterion, marked}
	for _, c := range []struct {
		name string
		act  store.TrackerAction
		to   string
		had  []string
	}{
		{"to a ticket", store.TrackerAction{From: "XY-4076", To: "XY-4077", Criteria: quotes}, "XY-4077", []string{"Search finds statements"}},
		{"split off", store.TrackerAction{From: "XY-4076", Title: "Export", Criteria: quotes}, "XY-4541", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, at, s, id := actionRig(t, desc, c.act)
			if !applyWith(t, r, s, id, "") {
				t.Fatalf("not applied: %s", applyErrorOf(t, r, id))
			}
			if got := tracker.CriteriaItems(at.description("XY-4076")); !slices.Equal(got, []string{"A chargeback is recorded"}) {
				t.Errorf("XY-4076 criteria = %q, want both moved off", got)
			}
			if got := tracker.CriteriaItems(at.description(c.to)); !slices.Equal(got, slices.Concat(c.had, want)) {
				t.Errorf("%s criteria = %q, want them as the source had them", c.to, got)
			}
		})
	}
}

const withoutExport = "Exports.\n\n## Acceptance criteria\n\n* A chargeback is recorded\n"

// A decision action whose criterion the source may still have is not marked
// applied because its target already has a matching one.
func TestAnActionTheSourceStillHasIsNotApplied(t *testing.T) {
	t.Parallel()
	desc := "Specs.\n\n## Acceptance criteria\n\n* A chargeback is recorded\n* See the spec.\n* See the spec!\n"
	r, at, s, id := actionRig(t, desc, store.TrackerAction{From: "XY-4076", To: "XY-4077", Criteria: []string{"See the spec"}})
	at.dmu.Lock()
	at.desc["XY-4077"] = dstDesc + "* See the spec\n"
	at.dmu.Unlock()
	if applyWith(t, r, s, id, "") {
		t.Fatal("applied though XY-4076 may still have the criterion")
	}
	if got := applyErrorOf(t, r, id); !strings.Contains(got, "by hand") {
		t.Errorf("apply error = %q, want what to do by hand", got)
	}
}

// fileByHand does what the report asks: files XY-9001 with the linked
// criterion and takes it off from, when the action moves it off one.
func fileByHand(at *actionTracker, from string) {
	at.dmu.Lock()
	defer at.dmu.Unlock()
	at.desc["XY-9001"] = "By hand.\n\n## Acceptance criteria\n\n* " + linkedCriterion + "\n"
	if from != "" {
		at.desc[from] = withoutExport
	}
}

// Following the report of a filing action that failed, by hand, ends with
// the action applied and no second ticket.
func TestAFilingActionMadeByHandAsReported(t *testing.T) {
	t.Parallel()
	for _, from := range []string{"XY-4076", ""} {
		t.Run("from "+from, func(t *testing.T) {
			t.Parallel()
			r, at, s, id := actionRig(t, linkedDesc, store.TrackerAction{From: from, Title: "Export", Criteria: []string{quotedPlain}})
			at.failCreate = errors.New("tracker is down")
			if applyWith(t, r, s, id, "") {
				t.Fatal("applied though the ticket could not be filed")
			}
			if got := applyErrorOf(t, r, id); !strings.Contains(got, `"filed KEY"`) {
				t.Fatalf("apply error = %q, want it to say to answer with the note \"filed KEY\"", got)
			}
			fileByHand(at, from)
			if !applyWith(t, r, s, id, "filed XY-9001.") {
				t.Fatalf("not applied: %s", applyErrorOf(t, r, id))
			}
			if got := at.filed(); len(got) != 0 {
				t.Errorf("afm filed %+v, want the hand-made ticket taken as the one", got)
			}
		})
	}
}

// A note naming a ticket without the criteria files nothing.
func TestAFiledNoteNamingTheWrongTicketFilesNothing(t *testing.T) {
	t.Parallel()
	r, at, s, id := actionRig(t, linkedDesc, store.TrackerAction{Title: "Export", Criteria: []string{quotedPlain}})
	at.failCreate = errors.New("tracker is down")
	if applyWith(t, r, s, id, "") {
		t.Fatal("applied though the ticket could not be filed")
	}
	at.failCreate = nil
	if applyWith(t, r, s, id, "filed XY-4077") {
		t.Fatal("applied though XY-4077 lacks the criteria")
	}
	if got := at.filed(); len(got) != 0 {
		t.Errorf("afm filed %+v, want nothing", got)
	}
}

// Where afm filed the ticket before failing, the report names it, and
// following it applies the action.
func TestAFiledActionThatFailedLaterIsFinishedByHand(t *testing.T) {
	t.Parallel()
	r, at, s, id := actionRig(t, linkedDesc, store.TrackerAction{From: "XY-4076", Title: "Export", Criteria: []string{quotedPlain}})
	at.failEdits = errors.New("tracker is down")
	if applyWith(t, r, s, id, "") {
		t.Fatal("applied though the source could not be edited")
	}
	if got := applyErrorOf(t, r, id); !strings.Contains(got, "XY-4541") || strings.Contains(got, "file a ticket") {
		t.Fatalf("apply error = %q, want it to name XY-4541 and not ask for another", got)
	}
	at.dmu.Lock()
	at.desc["XY-4076"] = withoutExport
	at.dmu.Unlock()
	if !applyWith(t, r, s, id, "") {
		t.Fatalf("not applied: %s", applyErrorOf(t, r, id))
	}
	if got := at.filed(); len(got) != 1 {
		t.Errorf("filed = %+v, want one ticket", got)
	}
}
