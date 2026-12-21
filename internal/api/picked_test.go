package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestPlanPassesPickedTicketsCleaned(t *testing.T) {
	var got PlanOptions
	b := &capturingBackend{fakeBackend: &fakeBackend{}, plan: &got}
	a := call(t, newTestServer(t, b), "POST", "/plans", `{"Mode":"make","Project":"Epic","Tickets":[" XY-1","XY-2","XY-1"]}`)
	if a.code != http.StatusOK {
		t.Fatalf("POST /plans = %d %s", a.code, a.body)
	}
	if !slices.Equal(got.Tickets, []string{"XY-1", "XY-2"}) {
		t.Errorf("Tickets = %q, want [XY-1 XY-2]", got.Tickets)
	}
	// The Plans page sends no By, so the plan is the UI's, as its approval is.
	if got.By != browserBy {
		t.Errorf("By = %q, want %q", got.By, browserBy)
	}
}

func TestPickedTicketsThatAreNotKeysAreRefused(t *testing.T) {
	for _, path := range []string{"/plans", "/runs"} {
		b := &fakeBackend{}
		a := call(t, newTestServer(t, b), "POST", path, `{"Mode":"make","Project":"Epic","Tickets":["XY-1,XY-2"]}`)
		if a.code != http.StatusBadRequest || !strings.Contains(a.body, "--ticket") {
			t.Errorf("POST %s = %d %s, want 400 naming --ticket", path, a.code, a.body)
		}
		if len(b.calls) != 0 {
			t.Errorf("POST %s called the backend: %v", path, b.calls)
		}
	}
}
