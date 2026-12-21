package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// heldFor records DEV-1 stalled with reason.
func (r *rig) heldFor(t *testing.T, reason string) {
	t.Helper()
	body, err := json.Marshal(stallBody{Reason: reason, PR: 7})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: EventStalled, Subject: "DEV-1", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// grantClaim grants DEV-1's claim, as the architect would.
func (r *rig) grantClaim(t *testing.T) {
	t.Helper()
	if err := r.store.SetLeaseState(context.Background(), r.runID, r.claimID(t, "DEV-1"), store.LeaseGranted, "it needs new endpoints"); err != nil {
		t.Fatal(err)
	}
}

// The one-time repair finds a ticket held for a turn with no report whose
// builder had a request open then, answered since.
func TestAnsweredSinceHeld(t *testing.T) {
	t.Parallel()
	noReport := "merging origin/main left conflicts the builder did not resolve in a.go: builder ended with no afm-report block"
	tests := []struct {
		name   string
		steps  func(t *testing.T, r *rig)
		answer bool
	}{
		{"claim granted after the hold", func(t *testing.T, r *rig) {
			r.claimAs(t, "DEV-1")
			r.heldFor(t, noReport)
			r.grantClaim(t)
		}, true},
		{"claim still open", func(t *testing.T, r *rig) {
			r.claimAs(t, "DEV-1")
			r.heldFor(t, noReport)
		}, false},
		{"claim granted before the hold", func(t *testing.T, r *rig) {
			r.claimAs(t, "DEV-1")
			r.grantClaim(t)
			r.heldFor(t, noReport)
		}, false},
		{"held for something else", func(t *testing.T, r *rig) {
			r.claimAs(t, "DEV-1")
			r.heldFor(t, "files are still in conflict")
			r.grantClaim(t)
		}, false},
		{"never held", func(t *testing.T, r *rig) {
			r.claimAs(t, "DEV-1")
			r.grantClaim(t)
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, "DEV-1")
			if err := r.store.SaveSurface(context.Background(), store.Surface{RunID: r.runID, Name: commands, Paths: []string{"internal/app/"}}); err != nil {
				t.Fatal(err)
			}
			tt.steps(t, r)
			got, err := AnsweredSinceHeld(context.Background(), r.store, r.runID, "DEV-1")
			if err != nil {
				t.Fatal(err)
			}
			checkAnswers(t, got, tt.answer)
		})
	}
}

// checkAnswers checks got is the claim's grant, when want, else nothing.
func checkAnswers(t *testing.T, got []Ask, want bool) {
	t.Helper()
	if !want {
		if len(got) != 0 {
			t.Errorf("answers = %+v, want none", got)
		}
		return
	}
	if len(got) != 1 || !strings.Contains(got[0].Answer, "granted") || !strings.Contains(AnswersNote(got), commands) {
		t.Errorf("answers = %+v, want the grant of the claim on %s", got, commands)
	}
}
