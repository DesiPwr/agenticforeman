package scheduler

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A command tracker writes criteria but not descriptions, and an option's
// actions edit through that write.
func TestADecisionActionMovesACriterionInACommandTracker(t *testing.T) {
	t.Parallel()
	ct, read := cmdTracker(t,
		fakeCmdTicket{Key: "XY-4076", Title: "Exports", Description: linkedDesc, Status: "Todo"},
		fakeCmdTicket{Key: "XY-4077", Title: "Search", Description: dstDesc, Status: "Todo"})
	r, _, s, id := actionRig(t, linkedDesc, store.TrackerAction{From: "XY-4076", To: "XY-4077", Criteria: []string{quotedPlain}})
	s.d.Tracker = ct
	if !applyWith(t, r, s, id, "") {
		t.Fatalf("not applied: %s", applyErrorOf(t, r, id))
	}
	if got := tracker.CriteriaItems(read("XY-4076").Description); !slices.Equal(got, []string{"A chargeback is recorded"}) {
		t.Errorf("XY-4076 criteria = %q, want the export criterion moved off", got)
	}
	if got := tracker.CriteriaItems(read("XY-4077").Description); !slices.Equal(got, []string{"Search finds statements", linkedCriterion}) {
		t.Errorf("XY-4077 criteria = %q, want the criterion as the source had it", got)
	}
}

// getOnlyTracker reads tickets and writes neither descriptions nor
// criteria: only a person changes them.
type getOnlyTracker struct {
	*fakeTracker
	gmu  sync.Mutex
	desc map[string]string
}

func (g *getOnlyTracker) Get(_ context.Context, key string) (tracker.Ticket, error) {
	g.gmu.Lock()
	defer g.gmu.Unlock()
	d, ok := g.desc[key]
	if !ok {
		return tracker.Ticket{}, fmt.Errorf("get %s: %w", key, tracker.ErrNotFound)
	}
	return tracker.Ticket{Key: key, Title: "Title " + key, Description: d}, nil
}

// Where afm cannot write criteria, following its report by hand and
// answering again applies the decision.
func TestAnActionMadeByHandWhereAfmCannotWrite(t *testing.T) {
	t.Parallel()
	r, _, s, id := actionRig(t, linkedDesc, store.TrackerAction{From: "XY-4076", To: "XY-4077", Criteria: []string{quotedPlain}})
	g := &getOnlyTracker{fakeTracker: r.tracker, desc: map[string]string{"XY-4076": linkedDesc, "XY-4077": dstDesc}}
	s.d.Tracker = g
	if applyWith(t, r, s, id, "") {
		t.Fatal("applied though afm cannot write criteria")
	}
	if got := applyErrorOf(t, r, id); !strings.Contains(got, "to XY-4077 and take them off XY-4076") {
		t.Fatalf("apply error = %q, want what to do by hand", got)
	}
	g.gmu.Lock()
	g.desc["XY-4076"] = withoutExport
	g.desc["XY-4077"] = dstDesc + "* " + linkedCriterion + "\n"
	g.gmu.Unlock()
	if !applyWith(t, r, s, id, "") {
		t.Fatalf("not applied: %s", applyErrorOf(t, r, id))
	}
}
