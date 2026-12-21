package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func (f *fakeBackend) RunPlan(_ context.Context, run RunRef) (PlanView, error) {
	return PlanView{Run: Run{ID: 4}, State: PlanWaiting}, f.record("plan of %s", run)
}

func (f *fakeBackend) ApprovePlan(_ context.Context, run RunRef, by string) (PlanView, error) {
	return PlanView{Run: Run{ID: 4}, State: PlanApproved, ApprovedBy: by}, f.record("approve plan of %s by %s", run, by)
}

func (f *fakeBackend) ApprovePlanSplit(_ context.Context, run RunRef, by, split string) (PlanView, error) {
	return PlanView{Run: Run{ID: 4}, State: PlanApproved, ApprovedBy: by}, f.record("approve plan of %s by %s %s split", run, by, split)
}

func (f *fakeBackend) RejectPlan(_ context.Context, run RunRef, by, reason string) (PlanView, error) {
	return PlanView{Run: Run{ID: 4}, State: PlanRejected, RejectedBy: by, RejectReason: reason},
		f.record("reject plan of %s by %s: %s", run, by, reason)
}

func (f *fakeBackend) DismissPlan(_ context.Context, run RunRef, by, reason string) (PlanView, error) {
	return PlanView{Run: Run{ID: 4}, State: PlanSuperseded, Superseded: "dismissed by " + by},
		f.record("dismiss plan of %s by %s: %s", run, by, reason)
}

func (f *fakeBackend) MovePlanTicket(_ context.Context, run RunRef, ticket, repo, by string) (PlanView, error) {
	return PlanView{Run: Run{ID: 4}, State: PlanWaiting, Tickets: []PlanTicket{{Key: ticket, Repo: repo, RepoWhy: "set by " + by}}},
		f.record("move %s of %s to %s by %s", ticket, run, repo, by)
}

func TestServerRoutesPlanCalls(t *testing.T) {
	tests := []struct {
		method, path, body string
		wantCall           string
		wantBody           string
	}{
		{"GET", "/runs/4/plan", "", "plan of 4", `"state":"waiting"`},
		{"GET", "/runs/latest/plan", "", "plan of latest", `"surfaces":[]`},
		{"POST", "/runs/4/plan/approve", `{"by":"ann"}`, "approve plan of 4 by ann", `"approved_by":"ann"`},
		// The browser does not know who it is, so the server names it.
		{"POST", "/runs/4/plan/approve", "", "approve plan of 4 by afm ui", `"state":"approved"`},
		// A plan proposing a foundation is approved with it or without it.
		{"POST", "/runs/4/plan/approve", `{"by":"ann","split":"with"}`, "approve plan of 4 by ann with split", `"approved_by":"ann"`},
		{"POST", "/runs/4/plan/approve", `{"split":"without"}`, "approve plan of 4 by afm ui without split", `"state":"approved"`},
		{"POST", "/runs/4/plan/reject", `{"by":"ann","reason":"split DEV-9"}`, "reject plan of 4 by ann: split DEV-9", `"reject_reason":"split DEV-9"`},
		{"POST", "/runs/4/plan/reject", `{}`, "reject plan of 4 by afm ui: ", `"state":"rejected"`},
		{"POST", "/runs/4/plan/dismiss", `{"by":"ann","reason":"stale"}`, "dismiss plan of 4 by ann: stale", `"superseded":"dismissed by ann"`},
		{"POST", "/runs/4/plan/tickets/XY-3770/repo", `{"repo":"o/web","by":"ann"}`, "move XY-3770 of 4 to o/web by ann", `"repo_why":"set by ann"`},
		{"POST", "/runs/4/plan/tickets/XY-3770/repo", `{"repo":"o/web"}`, "move XY-3770 of 4 to o/web by afm ui", `"repo":"o/web"`},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path+" "+tt.body, func(t *testing.T) {
			b := &fakeBackend{}
			ts := newTestServer(t, b)
			got := call(t, ts, tt.method, tt.path, tt.body)
			if got.code != http.StatusOK {
				t.Fatalf("status = %d, body %s", got.code, got.body)
			}
			if c := b.lastCall(); c != tt.wantCall {
				t.Fatalf("backend call = %q, want %q", c, tt.wantCall)
			}
			if !strings.Contains(got.body, tt.wantBody) {
				t.Fatalf("body %s does not contain %s", got.body, tt.wantBody)
			}
		})
	}
}

func TestServerRefusesABadPlanRun(t *testing.T) {
	ts := newTestServer(t, &fakeBackend{})
	for _, path := range []string{"/runs/nope/plan/approve", "/runs/0/plan/reject"} {
		if got := call(t, ts, "POST", path, ""); got.code != http.StatusBadRequest {
			t.Errorf("POST %s = %d %s, want 400", path, got.code, got.body)
		}
	}
	if got := call(t, ts, "POST", "/runs/4/plan/tickets/XY-1/repo", `{}`); got.code != http.StatusBadRequest {
		t.Errorf("moving a ticket to no repo = %d %s, want 400", got.code, got.body)
	}
	if got := call(t, ts, "GET", "/runs/-1/plan", ""); got.code != http.StatusBadRequest {
		t.Errorf("GET /runs/-1/plan = %d %s, want 400", got.code, got.body)
	}
}

// A plan being made sends every list of its progress as [], never null.
func TestPlanProgressListsAreNeverNull(t *testing.T) {
	v := PlanView{State: PlanPlanning, Progress: &PlanProgress{Total: 2, Tickets: []PlanningTicket{{Key: "A-1"}}}}.withLists()
	body, err := json.Marshal(v.Progress)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"produces":[]`, `"consumes":[]`, `"builds_on":[]`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("progress %s lacks %s", body, want)
		}
	}
	if v := (PlanView{State: PlanPlanning, Progress: &PlanProgress{}}).withLists(); v.Progress.Tickets == nil {
		t.Error("no tickets planned yet sends null")
	}
}
