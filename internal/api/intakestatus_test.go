package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func (f *fakeBackend) IntakeStatus(_ context.Context, id int64) (IntakeStatus, error) {
	return IntakeStatus{ID: id, Name: "prd-billing", Version: "1.3", Epic: "DEV-10", Stage: IntakeWaiting, Open: 1,
		Questions: []PersonDecision{{ID: 4, Asker: "intake-review", Question: "Net or gross?", Tickets: []string{"DEV-10"},
			Options: []string{"Net", "Gross"}, Recommended: 2, State: "open", IntakeID: id, Owner: "product",
			Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}}}}, f.record("intake status %d", id)
}

func TestIntakeStatusRoute(t *testing.T) {
	b := &fakeBackend{}
	a := call(t, newTestServer(t, b), "GET", "/intake/3/status", "")
	for _, want := range []string{`"stage":"waiting"`, `"open":1`, `"owner":"product"`, `"intake_id":3`, `"clauses":["prd-billing@v1.3#4.2.1.s1"]`, `"hold":[]`} {
		if a.code != http.StatusOK || !strings.Contains(a.body, want) {
			t.Errorf("status = %d %s, want %s", a.code, a.body, want)
		}
	}
	if b.lastCall() != "intake status 3" {
		t.Errorf("backend call = %q", b.lastCall())
	}
	if a := call(t, newTestServer(t, &fakeBackend{}), "GET", "/intake/x/status", ""); a.code != http.StatusBadRequest {
		t.Errorf("a bad id = %d, want 400", a.code)
	}
	st, err := newTestClient(t, &fakeBackend{}, testToken).IntakeStatus(context.Background(), 3)
	if err != nil || st.Stage != IntakeWaiting || len(st.Questions) != 1 || st.Questions[0].Owner != "product" {
		t.Errorf("IntakeStatus = %+v, %v", st, err)
	}
}
