package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func criteriaOf(items ...string) string {
	return "Latency.\n\n## Acceptance criteria\n\n* " + strings.Join(items, "\n* ") + "\n"
}

// Applying an action again takes nothing more off the source: a sibling
// that all but reads like the moved criterion stays, and does not stop the
// decision applying.
func TestApplyingAnActionAgainKeepsASibling(t *testing.T) {
	t.Parallel()
	const other = "A chargeback is recorded"
	for name, c := range map[string]struct{ moved, sibling, quote string }{
		"symbols":                 {"Latency is < 5s", "Latency is > 5s", "Latency is < 5s"},
		"symbols, quote retyped":  {"Latency is < 5s.", "Latency is > 5s.", "latency is < 5s"},
		"punctuation":             {"Exports run.", "Exports run!", "Exports run."},
		"letter case":             {"Set the ENV name", "Set the env name", "Set the ENV name"},
		"letter case and retyped": {"Set the `ENV` name.", "Set the env name.", "Set the ENV name."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, at, s, id := actionRig(t, criteriaOf(other, c.moved, c.sibling),
				store.TrackerAction{From: "XY-4076", To: "XY-4077", Criteria: []string{c.quote}})
			apply := actionsApplier(t, r, s, id)
			for try := range 3 {
				if err := apply(); err != nil {
					t.Fatalf("try %d: %v", try+1, err)
				}
				checkMovedOnce(t, at, c.moved, []string{other, c.sibling})
			}
		})
	}
}

// checkMovedOnce checks XY-4076 keeps exactly kept and XY-4077 gained
// moved, once.
func checkMovedOnce(t *testing.T, at *actionTracker, moved string, kept []string) {
	t.Helper()
	if got := tracker.CriteriaItems(at.description("XY-4076")); !slices.Equal(got, kept) {
		t.Fatalf("XY-4076 criteria = %q, want the sibling kept", got)
	}
	if got := tracker.CriteriaItems(at.description("XY-4077")); !slices.Contains(got, moved) || len(got) != 2 {
		t.Fatalf("XY-4077 criteria = %q, want the moved criterion once", got)
	}
}

// actionsApplier applies option 1's actions of decision id each time it is
// called, as a retry does.
func actionsApplier(t *testing.T, r *rig, s *Scheduler, id int64) func() error {
	t.Helper()
	d, err := r.store.PersonDecisionByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	d.Answer = 1
	return func() error {
		a := &applying{d: d, tell: map[string][]string{}, changed: map[string][]string{}}
		return s.applyActions(context.Background(), newLoop(), a)
	}
}

// A request made by hand is applied though the source keeps a criterion
// that differs from the moved one only in a symbol.
func TestARequestMadeByHandKeepsASibling(t *testing.T) {
	t.Parallel()
	ct, read := cmdTracker(t,
		fakeCmdTicket{Key: "XY-4076", Title: "Latency", Description: criteriaOf("Latency is > 5s"), Status: "Todo"},
		fakeCmdTicket{Key: "XY-4077", Title: "Search", Description: criteriaOf("Latency is < 5s"), Status: "Todo"})
	_, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4076", Summary: "Move", Criterion: "Latency is < 5s",
		MoveTo: []string{"XY-4077"}, ProposedBy: "qa"})
	if d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, want it applied", d)
	}
	if got := tracker.CriteriaItems(read("XY-4076").Description); !slices.Equal(got, []string{"Latency is > 5s"}) {
		t.Errorf("XY-4076 criteria = %q, want the sibling kept", got)
	}
}

// A move a person made by hand leaves the source's sibling where it is.
func TestAnActionMadeByHandKeepsASibling(t *testing.T) {
	t.Parallel()
	const sibling = "Latency is > 5s"
	for name, quote := range map[string]string{"as written": "Latency is < 5s", "retyped": "latency is < 5s"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, at, s, id := actionRig(t, criteriaOf(sibling),
				store.TrackerAction{From: "XY-4076", To: "XY-4077", Criteria: []string{quote}})
			at.dmu.Lock()
			at.desc["XY-4077"] = criteriaOf("Latency is < 5s")
			at.dmu.Unlock()
			if !applyWith(t, r, s, id, "") {
				t.Fatalf("not applied: %s", applyErrorOf(t, r, id))
			}
			if got := tracker.CriteriaItems(at.description("XY-4076")); !slices.Equal(got, []string{sibling}) {
				t.Errorf("XY-4076 criteria = %q, want the sibling kept", got)
			}
		})
	}
}
