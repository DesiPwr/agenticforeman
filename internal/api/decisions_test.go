package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func (f *fakeBackend) Decisions(_ context.Context, run RunRef) ([]PlanDecision, error) {
	if f.empty {
		return nil, f.record("decisions of %s", run)
	}
	// Tickets left nil, as a backend may: the answer still lists [].
	return []PlanDecision{{ID: 2, Kind: "lease", Question: "Grant or refuse?", Answer: "granted", Reason: "free"}},
		f.record("decisions of %s", run)
}

func TestServerRoutesDecisions(t *testing.T) {
	tests := []struct {
		path      string
		empty     bool
		wantCall  string
		wantBodys []string
	}{
		{"/runs/4/decisions", false, "decisions of 4", []string{`"kind":"lease"`, `"answer":"granted"`, `"tickets":[]`}},
		{"/runs/latest/decisions", true, "decisions of latest", []string{`[]`}},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			b := &fakeBackend{empty: tt.empty}
			ts := newTestServer(t, b)
			got := call(t, ts, "GET", tt.path, "")
			if got.code != http.StatusOK {
				t.Fatalf("status = %d, body %s", got.code, got.body)
			}
			if c := b.lastCall(); c != tt.wantCall {
				t.Fatalf("backend call = %q, want %q", c, tt.wantCall)
			}
			for _, want := range tt.wantBodys {
				if !strings.Contains(got.body, want) {
					t.Errorf("body %s does not contain %s", got.body, want)
				}
			}
		})
	}
	if got := call(t, newTestServer(t, &fakeBackend{}), "GET", "/runs/nope/decisions", ""); got.code != http.StatusBadRequest {
		t.Errorf("GET /runs/nope/decisions = %d %s, want 400", got.code, got.body)
	}
}
