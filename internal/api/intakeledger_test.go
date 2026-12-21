package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/intake"
)

func (f *fakeBackend) IntakeDrafts(_ context.Context, id int64) ([]Draft, error) {
	if f.empty {
		return nil, f.record("drafts %d", id)
	}
	return []Draft{{ID: "T1", Summary: "Show totals", Kind: "consumer", Repo: "web", Size: "M",
		Criteria: []string{"Shows net"}, DependsOn: []string{}, Clauses: []string{"prd@v1#1.s1"}}}, f.record("drafts %d", id)
}

func (f *fakeBackend) IntakeLedger(_ context.Context, id int64) (IntakeLedger, error) {
	return IntakeLedger{ID: id, Rows: []LedgerRow{
		{Clause: Clause{ID: "prd@v1#1.s1", Text: "Totals show."}, Status: "carried", Drafts: []string{"T1"},
			Flags: []intake.Flag{{Draft: "T1", Criterion: "Totals stay unchanged", Clause: "prd@v1#1.s1", Why: "keeps totals"}}},
		{Clause: Clause{ID: "prd@v1#2.s1", Text: "Exports."}, Status: "uncarried"},
	}, Uncarried: []string{"prd@v1#2.s1"}, Flagged: []string{"prd@v1#1.s1"}}, f.record("ledger %d", id)
}

func TestIntakeDraftsAndLedgerRoutes(t *testing.T) {
	tests := []struct {
		name, path string
		empty      bool
		wantCall   string
		wantBody   []string
	}{
		{name: "drafts", path: "/intake/3/drafts", wantCall: "drafts 3",
			wantBody: []string{`"summary":"Show totals"`, `"size":"M"`, `"depends_on":[]`, `"clauses":["prd@v1#1.s1"]`}},
		{name: "no drafts", path: "/intake/3/drafts", empty: true, wantCall: "drafts 3", wantBody: []string{"[]"}},
		{name: "ledger", path: "/intake/3/ledger", wantCall: "ledger 3",
			wantBody: []string{`"status":"uncarried"`, `"uncarried":["prd@v1#2.s1"]`, `"drafts":["T1"]`,
				`"flags":[{"draft":"T1","criterion":"Totals stay unchanged","clause":"prd@v1#1.s1","why":"keeps totals"}]`, `"flagged":["prd@v1#1.s1"]`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{empty: tt.empty}
			a := call(t, newTestServer(t, b), "GET", tt.path, "")
			if a.code != http.StatusOK {
				t.Fatalf("GET %s = %d %s", tt.path, a.code, a.body)
			}
			for _, w := range tt.wantBody {
				if !strings.Contains(a.body, w) {
					t.Errorf("GET %s = %s, want %s", tt.path, a.body, w)
				}
			}
			if b.lastCall() != tt.wantCall {
				t.Errorf("backend call = %q, want %q", b.lastCall(), tt.wantCall)
			}
		})
	}
}

func TestIntakeDraftsAndLedgerRefuseABadID(t *testing.T) {
	for _, path := range []string{"/intake/x/drafts", "/intake/0/ledger"} {
		if a := call(t, newTestServer(t, &fakeBackend{}), "GET", path, ""); a.code != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400", path, a.code)
		}
	}
}

func TestIntakeDraftsAndLedgerClient(t *testing.T) {
	b := &fakeBackend{}
	c := newTestClient(t, b, testToken)
	ctx := context.Background()
	ds, err := c.IntakeDrafts(ctx, 3)
	if err != nil || len(ds) != 1 || ds[0].Size != "M" || ds[0].Clauses[0] != "prd@v1#1.s1" {
		t.Errorf("IntakeDrafts = %+v, %v", ds, err)
	}
	l, err := c.IntakeLedger(ctx, 3)
	if err != nil || l.ID != 3 || len(l.Rows) != 2 || l.Rows[0].Flags[0].Draft != "T1" || l.Uncarried[0] != "prd@v1#2.s1" {
		t.Errorf("IntakeLedger = %+v, %v", l, err)
	}
}
