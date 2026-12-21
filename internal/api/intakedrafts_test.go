package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func (f *fakeBackend) DecideDraft(_ context.Context, id int64, draft string, d DraftDecision) (Draft, error) {
	desc := ""
	if d.Description != nil {
		desc = " desc=" + *d.Description
	}
	if len(d.NotDependsOn) > 0 {
		desc += " not=" + strings.Join(d.NotDependsOn, "|")
	}
	err := f.record("decide %d %s %s %s %s %s%s", id, draft, d.Action, d.Title, strings.Join(d.Criteria, "|"), d.By, desc)
	if draft == "D9" {
		return Draft{}, fmt.Errorf("draft D9: %w", ErrNotFound)
	}
	if draft == "D8" {
		return Draft{}, fmt.Errorf("draft D8 is already BILL-2: %w", ErrConflict)
	}
	return Draft{ID: draft, State: d.Action}, err
}

func (f *fakeBackend) ApproveIntake(_ context.Context, id int64, o CreateOptions) (CreateResult, error) {
	err := f.record("approve intake %d %s %s %s", id, o.By, o.Team, o.Pack)
	if id == 8 {
		return CreateResult{}, fmt.Errorf("intake 8: drafts wait: %w", ErrConflict)
	}
	return CreateResult{Epic: "BILL-1", Created: []string{"BILL-2"}, Plan: "afm plan --project BILL-1",
		Drafts: []Draft{{ID: "D1", State: DraftCreated, Ticket: "BILL-2"}}}, err
}

func (f *fakeBackend) CreateIntakeTickets(_ context.Context, id int64, o CreateOptions) (CreateResult, error) {
	err := f.record("create intake %d %s %s %s", id, o.By, o.Team, o.Pack)
	return CreateResult{Epic: "BILL-1"}, err
}

func TestServerRoutesDraftCalls(t *testing.T) {
	tests := []struct {
		method, path, body string
		code               int
		call               string
		want               string
	}{
		{"POST", "/intake/3/drafts/D1/approve", `{"by":"ann"}`, http.StatusOK, "decide 3 D1 approve   ann", `"state":"approve"`},
		{"POST", "/intake/3/drafts/D1/drop", `{"by":"ann"}`, http.StatusOK, "decide 3 D1 drop   ann", `"criteria":[]`},
		{"PUT", "/intake/3/drafts/D1", `{"title":"New","criteria":["a","b"],"by":"ann"}`, http.StatusOK, "decide 3 D1 edit New a|b ann", `"id":"D1"`},
		{"PUT", "/intake/3/drafts/D1", `{"title":"New","criteria":["a"],"description":"As a buyer.","by":"ann"}`, http.StatusOK,
			"decide 3 D1 edit New a ann desc=As a buyer.", `"id":"D1"`},
		{"PUT", "/intake/3/drafts/D1", `{"title":"New","criteria":["a"],"description":"","by":"ann"}`, http.StatusOK,
			"decide 3 D1 edit New a ann desc=", `"id":"D1"`},
		{"PUT", "/intake/3/drafts/D1", `{"title":"New","criteria":["a"],"not_depends_on":["D2"],"by":"ann"}`, http.StatusOK,
			"decide 3 D1 edit New a ann not=D2", `"id":"D1"`},
		{"POST", "/intake/3/drafts/D9/approve", `{}`, http.StatusNotFound, "decide 3 D9 approve   afm ui", ""},
		{"POST", "/intake/3/drafts/D8/drop", `{"by":"ann"}`, http.StatusConflict, "decide 3 D8 drop   ann", "BILL-2"},
		{"POST", "/intake/x/drafts/D1/drop", `{}`, http.StatusBadRequest, "", ""},
		{"POST", "/intake/3/approve", `{"by":"ann","team":"DEV","pack":"/p"}`, http.StatusOK, "approve intake 3 ann DEV /p", `"created":["BILL-2"]`},
		{"POST", "/intake/8/approve", `{"by":"ann"}`, http.StatusConflict, "approve intake 8 ann  ", "drafts wait"},
		{"POST", "/intake/3/create", `{"by":"ann"}`, http.StatusOK, "create intake 3 ann  ", `"held":[]`},
		{"POST", "/intake/3/create", ``, http.StatusOK, "create intake 3 afm ui  ", `"drafts":[]`},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			b := &fakeBackend{}
			got := call(t, newTestServer(t, b), tt.method, tt.path, tt.body)
			if got.code != tt.code || b.lastCall() != tt.call {
				t.Fatalf("= %d %s, call %q; want %d %q", got.code, got.body, b.lastCall(), tt.code, tt.call)
			}
			if !strings.Contains(got.body, tt.want) {
				t.Errorf("body %s lacks %s", got.body, tt.want)
			}
		})
	}
}

func TestServerRefusesAnEditWithNoTitle(t *testing.T) {
	b := &fakeBackend{}
	got := call(t, newTestServer(t, b), "PUT", "/intake/3/drafts/D1", `{"criteria":["a"]}`)
	if got.code != http.StatusBadRequest || b.lastCall() != "" {
		t.Errorf("= %d %s, call %q; want 400 and no call", got.code, got.body, b.lastCall())
	}
}

func TestClientDraftCalls(t *testing.T) {
	ctx := context.Background()
	b := &fakeBackend{}
	c := newTestClient(t, b, testToken)
	if d, err := c.DecideDraft(ctx, 3, "D1", DraftDecision{Action: DraftApprove, By: "ann"}); err != nil || d.State != "approve" {
		t.Errorf("approve = %+v, %v", d, err)
	}
	if d, err := c.DecideDraft(ctx, 3, "D1", DraftDecision{Action: DraftEdit, Title: "New", Criteria: []string{"a"}, By: "ann"}); err != nil || d.ID != "D1" {
		t.Errorf("edit = %+v, %v", d, err)
	}
	if b.lastCall() != "decide 3 D1 edit New a ann" {
		t.Errorf("last call %q", b.lastCall())
	}
	if _, err := c.DecideDraft(ctx, 3, "D1", DraftDecision{Action: "maybe"}); err == nil {
		t.Error("an unknown action succeeded")
	}
	r, err := c.ApproveIntake(ctx, 3, CreateOptions{By: "ann", Team: "DEV"})
	if err != nil || r.Plan != "afm plan --project BILL-1" || r.Drafts[0].Ticket != "BILL-2" {
		t.Errorf("ApproveIntake = %+v, %v", r, err)
	}
	if b.lastCall() != "approve intake 3 ann DEV " {
		t.Errorf("last call %q, want the team sent", b.lastCall())
	}
	if r, err := c.CreateIntakeTickets(ctx, 3, CreateOptions{By: "ann", Team: "BILL"}); err != nil || r.Epic != "BILL-1" {
		t.Errorf("CreateIntakeTickets = %+v, %v", r, err)
	}
	if b.lastCall() != "create intake 3 ann BILL " {
		t.Errorf("last call %q, want the team sent", b.lastCall())
	}
}
