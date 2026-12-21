package scheduler

import (
	"context"
	"encoding/json"
	"testing"
)

// lastMove is the ticket's latest ticket_moved record, empty for none.
func lastMove(t *testing.T, r *rig, key string) MovedBody {
	t.Helper()
	var moved MovedBody
	evs, err := r.store.ListEvents(context.Background(), r.runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Subject == key && e.Kind == EventMoved {
			if err := json.Unmarshal([]byte(e.Body), &moved); err != nil {
				t.Fatal(err)
			}
		}
	}
	return moved
}
