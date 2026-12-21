package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// A ticket whose lease the conductor takes back from the worker
// it was placed on is placed again, here on the conductor, rather than
// stalled; the record says where it went and why.
func TestATicketTakenBackFromAWorkerIsPlacedAgain(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 2, map[string]int{"ann-mbp": 1})
	w.buildErr = fmt.Errorf("%w: lease 7 was taken back: ann-mbp checks in without it; the worker never took it", ErrTakenBack)
	done := runAsync(context.Background(), r.scheduler(t, 1))
	started(t, r)
	key := workerStarted(t, w)
	close(w.release)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, key).State; got != StateDone {
		t.Errorf("%s = %q after its worker's lease was taken back; want done on the conductor, not stalled", key, got)
	}
	if len(r.builder.starts) != 2 {
		t.Errorf("conductor builders = %d; want 2, the taken-back ticket built there too", len(r.builder.starts))
	}
	if last := lastPlaced(t, r, key); last.Machine != Conductor || !strings.Contains(last.Why, "taken back from ann-mbp") ||
		!strings.Contains(last.Why, "never took it") {
		t.Errorf("last placement of %s = %+v; want the conductor, saying it was taken back from ann-mbp and why", key, last)
	}
	if moved := lastMoved(t, r, key); moved == nil || moved.From != "ann-mbp" || moved.To != Conductor ||
		!strings.Contains(moved.Why, "never took it") {
		t.Errorf("moved = %+v; want ann-mbp to the conductor, saying why", moved)
	}
}

// lastPlaced is key's last placed event.
func lastPlaced(t *testing.T, r *rig, key string) Placed {
	t.Helper()
	var last Placed
	for _, e := range placedEvents(t, r) {
		if e.Subject == key {
			last = decodePlaced(t, e.Body)
		}
	}
	return last
}

// lastMoved is key's last moved event, nil when it has none.
func lastMoved(t *testing.T, r *rig, key string) *MovedBody {
	t.Helper()
	evs, err := r.store.ListEvents(context.Background(), r.runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var moved *MovedBody
	for _, e := range evs {
		if e.Kind != EventMoved || e.Subject != key {
			continue
		}
		moved = &MovedBody{}
		if err := json.Unmarshal([]byte(e.Body), moved); err != nil {
			t.Fatal(err)
		}
	}
	return moved
}
