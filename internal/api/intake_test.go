package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func (f *fakeBackend) Intake(_ context.Context, r IntakeRequest) (IntakeDoc, error) {
	return IntakeDoc{ID: 3, Name: r.Name, Epic: r.Epic, Format: r.Format, Version: "1.3", Clauses: 2, By: r.By},
		f.record("intake %s %s %s v=%s by=%s", r.Name, r.Epic, r.Format, r.Version, r.By)
}

func (f *fakeBackend) IntakeDocs(context.Context) ([]IntakeDoc, error) {
	if f.empty {
		return nil, f.record("intake docs")
	}
	return []IntakeDoc{{ID: 3, Name: "prd-billing", Version: "1.3", Created: time.Unix(0, 0)}}, f.record("intake docs")
}

func (f *fakeBackend) IntakeClauses(_ context.Context, id int64) ([]Clause, error) {
	if f.empty {
		return nil, f.record("intake clauses %d", id)
	}
	return []Clause{{ID: "prd-billing@v1.3#4.2.1.s1", Requirement: "4.2.1", Sentence: 1, Text: "Totals add up."}},
		f.record("intake clauses %d", id)
}

func TestIntakeRoutes(t *testing.T) {
	tests := []struct {
		name, method, path, body string
		empty                    bool
		wantCall, wantBody       string
	}{
		{name: "take in", method: "POST", path: "/intake", body: `{"name":"prd-billing","epic":"DEV-10","format":"markdown","text":"# x","by":"ann"}`,
			wantCall: "intake prd-billing DEV-10 markdown v= by=ann", wantBody: `"id":3`},
		{name: "list", method: "GET", path: "/intake", wantCall: "intake docs", wantBody: `"name":"prd-billing"`},
		{name: "list none", method: "GET", path: "/intake", empty: true, wantCall: "intake docs", wantBody: "[]"},
		{name: "clauses", method: "GET", path: "/intake/3/clauses", wantCall: "intake clauses 3", wantBody: `"id":"prd-billing@v1.3#4.2.1.s1"`},
		{name: "no clauses", method: "GET", path: "/intake/3/clauses", empty: true, wantCall: "intake clauses 3", wantBody: "[]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{empty: tt.empty}
			a := call(t, newTestServer(t, b), tt.method, tt.path, tt.body)
			if a.code != http.StatusOK || !strings.Contains(a.body, tt.wantBody) {
				t.Errorf("%s %s = %d %s, want %s", tt.method, tt.path, a.code, a.body, tt.wantBody)
			}
			if b.lastCall() != tt.wantCall {
				t.Errorf("backend call = %q, want %q", b.lastCall(), tt.wantCall)
			}
		})
	}
}

func TestIntakeClauseLeavesOutAnEmptyLabel(t *testing.T) {
	a := call(t, newTestServer(t, &fakeBackend{}), "GET", "/intake/3/clauses", "")
	if strings.Contains(a.body, `"label"`) {
		t.Errorf("a clause with no label sent one: %s", a.body)
	}
}

func TestIntakeRefusals(t *testing.T) {
	tests := []struct {
		name, method, path, body string
		err                      error
		code                     int
	}{
		{name: "no name", method: "POST", path: "/intake", body: `{"epic":"DEV-1","format":"markdown","text":"x"}`, code: http.StatusBadRequest},
		{name: "bad name", method: "POST", path: "/intake", body: `{"name":"PRD Billing","epic":"DEV-1","format":"markdown","text":"x"}`, code: http.StatusBadRequest},
		{name: "no epic", method: "POST", path: "/intake", body: `{"name":"prd","format":"markdown","text":"x"}`, code: http.StatusBadRequest},
		{name: "no text", method: "POST", path: "/intake", body: `{"name":"prd","epic":"DEV-1","format":"markdown","text":"  "}`, code: http.StatusBadRequest},
		{name: "not JSON", method: "POST", path: "/intake", body: `{`, code: http.StatusBadRequest},
		{name: "repeated version", method: "POST", path: "/intake", body: `{"name":"prd","epic":"DEV-1","format":"markdown","text":"x"}`,
			err: fmt.Errorf("prd v1.3 is already taken in as intake 2: %w", ErrConflict), code: http.StatusConflict},
		{name: "no version", method: "POST", path: "/intake", body: `{"name":"prd","epic":"DEV-1","format":"markdown","text":"x"}`,
			err: fmt.Errorf("no version: %w", ErrInvalid), code: http.StatusBadRequest},
		{name: "unknown intake", method: "GET", path: "/intake/9/clauses", err: fmt.Errorf("intake 9: %w", ErrNotFound), code: http.StatusNotFound},
		{name: "id not a number", method: "GET", path: "/intake/x/clauses", code: http.StatusBadRequest},
		{name: "id not positive", method: "GET", path: "/intake/0/clauses", code: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{err: tt.err}
			if a := call(t, newTestServer(t, b), tt.method, tt.path, tt.body); a.code != tt.code {
				t.Errorf("%s %s = %d %s, want %d", tt.method, tt.path, a.code, a.body, tt.code)
			}
			if tt.err == nil && b.lastCall() != "" {
				t.Errorf("a refused call reached the backend: %q", b.lastCall())
			}
		})
	}
}

func TestClientIntake(t *testing.T) {
	ctx := context.Background()
	b := &fakeBackend{}
	c := newTestClient(t, b, testToken)
	d, err := c.Intake(ctx, IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: "# x", Version: "1.3", By: "ann"})
	if err != nil || d.ID != 3 || d.Clauses != 2 {
		t.Fatalf("Intake = %+v, %v", d, err)
	}
	if b.lastCall() != "intake prd-billing DEV-10 markdown v=1.3 by=ann" {
		t.Errorf("backend call = %q", b.lastCall())
	}
	docs, err := c.IntakeDocs(ctx)
	if err != nil || len(docs) != 1 || !docs[0].Created.Equal(time.Unix(0, 0)) {
		t.Errorf("IntakeDocs = %+v, %v", docs, err)
	}
	cs, err := c.IntakeClauses(ctx, 3)
	if err != nil || len(cs) != 1 || cs[0].Requirement != "4.2.1" || cs[0].Sentence != 1 {
		t.Errorf("IntakeClauses = %+v, %v", cs, err)
	}
	b.err = fmt.Errorf("taken: %w", ErrConflict)
	if _, err := c.Intake(ctx, IntakeRequest{Name: "prd", Epic: "DEV-1", Format: "markdown", Text: "x"}); !errors.Is(err, ErrConflict) ||
		!strings.Contains(err.Error(), "taken") {
		t.Errorf("a repeated version: %v, want ErrConflict with the server's message", err)
	}
}
