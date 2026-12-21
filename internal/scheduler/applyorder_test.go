package scheduler

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// linkTracker is the criteria tracker that also keeps links, as Linear
// does: a link already there is left as it is. writes counts the links it
// added.
type linkTracker struct {
	*criteriaTracker
	lmu    sync.Mutex
	links  []string
	writes int
}

func (l *linkTracker) Link(_ context.Context, from, to string, kind tracker.LinkKind) error {
	l.lmu.Lock()
	defer l.lmu.Unlock()
	link := fmt.Sprintf("%s %s %s", from, kind, to)
	if slices.Contains(l.links, link) {
		return nil
	}
	l.links = append(l.links, link)
	l.writes++
	return nil
}

func (l *linkTracker) linked() ([]string, int) {
	l.lmu.Lock()
	defer l.lmu.Unlock()
	return slices.Clone(l.links), l.writes
}

// applyOrder runs a decision, holding DEV-138 for it, with the
// architect also ordering DEV-138 after DEV-137, in a tracker that has the
// links there already.
func applyOrder(t *testing.T, there []string) (*rig, *linkTracker) {
	t.Helper()
	ctx := context.Background()
	r := newRig(t, "DEV-138")
	lt := &linkTracker{criteriaTracker: newCriteriaTracker(r.tracker, map[string]string{"DEV-137": criteria137, "DEV-138": criteria138}), links: there}
	r.timelineV2(t)
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-137", State: StateDone}); err != nil {
		t.Fatal(err)
	}
	d := fileHold(t, r)
	r.proposeV3OnResume(t, "DEV-138")
	a := run44Architect()
	a.apply.Order = []plan.Order{{Ticket: "DEV-138", After: "DEV-137"}}
	s := r.brokered(t, 1, a)
	s.d.Tracker, s.d.Decisions = lt, r.store
	done := runAsync(ctx, s)
	answer(t, r, d.ID)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return r, lt
}

// An answer such as "X stays held until Y merges" once lived only in afm's
// store, while a later plan read the tracker's blocks link. An answer that
// orders two tickets is written as exactly one tracker blocks link, the ticket waited for blocking the one
// that waits, never the reverse; one already there is not written again.
// The applied step names the link.
func TestAnAnswerThatOrdersTwoTicketsWritesOneBlocksLink(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		there  bool
		writes int
	}{
		{name: "the link is written", writes: 1},
		{name: "a link already there is not written again", there: true, writes: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var there []string
			if tt.there {
				there = []string{"DEV-137 blocks DEV-138"}
			}
			r, lt := applyOrder(t, there)
			links, writes := lt.linked()
			if want := []string{"DEV-137 blocks DEV-138"}; !slices.Equal(links, want) || writes != tt.writes {
				t.Errorf("links = %q with %d written, want %q with %d written", links, writes, want, tt.writes)
			}
			step, ok := r.applySteps(t, "DEV-138")[StepOrdered]
			if !ok || step.Link != "DEV-137 blocks DEV-138" || !strings.Contains(step.Detail, "DEV-137 blocks DEV-138") {
				t.Errorf("ordered step = %+v (found %v), want it to name the link DEV-137 blocks DEV-138", step, ok)
			}
		})
	}
}
