package scheduler

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// commentedTracker is a fakeTracker that also reads comments.
type commentedTracker struct{ *fakeTracker }

func (c commentedTracker) Comments(_ context.Context, key string) ([]tracker.Comment, error) {
	var out []tracker.Comment
	for _, body := range c.commentsOn(key) {
		out = append(out, tracker.Comment{Body: body})
	}
	return out, nil
}

// A merge a run sees keeps what its ticket said by then, for a tester's
// later answer to be told from it.
func TestAMergeKeepsTheTicketsComments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	r.tracker.comments["DEV-1"] = []string{"Criteria agreed."}
	s := r.scheduler(t, 1)
	s.d.Tracker = commentedTracker{r.tracker}

	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	said, err := r.store.MergeComments(ctx, "DEV-1", r.ticket(t, "DEV-1").PR)
	if err != nil || !slices.Equal(said, []store.SaidComment{{Body: "Criteria agreed."}}) {
		t.Errorf("kept comments = %+v, %v; want the one on the ticket", said, err)
	}
}
