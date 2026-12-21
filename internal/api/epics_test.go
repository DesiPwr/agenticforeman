package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func (f *fakeBackend) StartEpic(_ context.Context, r EpicRequest) (Epic, error) {
	return Epic{EpicRow: EpicRow{Epic: r.Epic, Path: r.Path, Stage: EpicReviewing}}, f.record("start epic %s path=%s by=%s", r.Epic, r.Path, r.By)
}

func (f *fakeBackend) Epics(context.Context) ([]EpicRow, error) {
	if f.empty {
		return nil, f.record("epics")
	}
	return []EpicRow{{Epic: "SHOP-1", Name: "shop", Latest: "1.0", Stage: EpicBuilding, Created: 2, Built: 1}}, f.record("epics")
}

func (f *fakeBackend) Epic(_ context.Context, epic string) (Epic, error) {
	if epic == "NOPE-1" {
		return Epic{}, fmt.Errorf("epic %s: %w", epic, ErrNotFound)
	}
	return Epic{EpicRow: EpicRow{Epic: epic, Stage: EpicDraftsReady, Waiting: 1}, Drafts: []EpicDraft{{Draft: Draft{ID: "T1"}, Intake: 3}}},
		f.record("epic %s", epic)
}

func (f *fakeBackend) ApproveEpic(_ context.Context, epic, by string) (EpicApproval, error) {
	return EpicApproval{Epic: epic, Approved: 2}, f.record("approve epic %s by=%s", epic, by)
}

func (f *fakeBackend) ApproveEpicChange(_ context.Context, epic string, id int64, by string) (EpicApproval, error) {
	return EpicApproval{Epic: epic, Approved: 1}, f.record("approve epic change %s %d by=%s", epic, id, by)
}

func (f *fakeBackend) DismissEpicChange(_ context.Context, epic string, id int64, by, reason string) (EpicDismissal, error) {
	return EpicDismissal{Epic: epic, Dismissed: []int64{id}}, f.record("dismiss epic change %s %d by=%s reason=%s", epic, id, by, reason)
}

func (f *fakeBackend) DismissEpicChanges(_ context.Context, epic, by, reason string) (EpicDismissal, error) {
	return EpicDismissal{Epic: epic}, f.record("dismiss epic changes %s by=%s reason=%s", epic, by, reason)
}

func (f *fakeBackend) SetEpicSettings(_ context.Context, epic string, s EpicSettings) (Epic, error) {
	return Epic{EpicRow: EpicRow{Epic: epic}, AutoApply: s.AutoApply}, f.record("epic settings %s auto=%t by=%s", epic, s.AutoApply, s.By)
}

func (f *fakeBackend) RestartEpic(_ context.Context, epic, by string) (Epic, error) {
	return Epic{EpicRow: EpicRow{Epic: epic, Stage: EpicBuilt}}, f.record("restart epic %s by=%s", epic, by)
}

func (f *fakeBackend) BuildEpic(_ context.Context, epic string, o EpicBuildOptions) (Epic, error) {
	if epic == "NOPE-1" {
		return Epic{}, fmt.Errorf("epic %s: %w", epic, ErrNotFound)
	}
	return Epic{EpicRow: EpicRow{Epic: epic, Stage: EpicBuilding}, EpicBuildState: EpicBuildState{Planning: true}},
		f.record("build epic %s project=%s builders=%d usage=%v weekly=%v by=%s", epic, o.Project, o.Builders, o.UsageMax, o.WeeklyCap, o.By)
}

func (f *fakeBackend) RefreshEpic(_ context.Context, epic string) (Epic, error) {
	if epic == "NOPE-1" {
		return Epic{}, fmt.Errorf("epic %s: %w", epic, ErrNotFound)
	}
	return Epic{EpicRow: EpicRow{Epic: epic, CountsRefreshing: true}}, f.record("refresh epic %s", epic)
}

func TestEpicRoutes(t *testing.T) {
	tests := []struct {
		method, path, body string
		code               int
		call               string
		has                []string
	}{
		{"POST", "/epics", `{"epic":"SHOP-1","path":"/src/p/shop.md","by":"ann"}`, http.StatusOK, "start epic SHOP-1 path=/src/p/shop.md by=ann",
			[]string{`"stage":"reviewing"`, `"drafts":[]`, `"changes":[]`, `"questions":[]`, `"applied":[]`}},
		{"GET", "/epics", "", http.StatusOK, "epics", []string{`"built":1`, `"created":2`}},
		{"GET", "/epics/SHOP-1", "", http.StatusOK, "epic SHOP-1", []string{`"stage":"drafts ready"`, `"waiting":1`, `"intake":3`, `"criteria":[]`}},
		{"GET", "/epics/NOPE-1", "", http.StatusNotFound, "", nil},
		{"POST", "/epics/SHOP-1/approve", `{"by":"ann"}`, http.StatusOK, "approve epic SHOP-1 by=ann", []string{`"approved":2`, `"created":[]`}},
		{"POST", "/epics/SHOP-1/changes/4/approve", `{"by":"ann"}`, http.StatusOK, "approve epic change SHOP-1 4 by=ann",
			[]string{`"approved":1`, `"created":[]`, `"problems":[]`}},
		{"POST", "/epics/SHOP-1/changes/x/approve", `{}`, http.StatusBadRequest, "", nil},
		{"POST", "/epics/SHOP-1/changes/4/dismiss", `{"by":"ann","reason":"duplicate"}`, http.StatusOK,
			"dismiss epic change SHOP-1 4 by=ann reason=duplicate", []string{`"dismissed":[4]`}},
		{"POST", "/epics/SHOP-1/changes/4/dismiss", `{"by":"ann"}`, http.StatusBadRequest, "", nil},
		{"POST", "/epics/SHOP-1/changes/x/dismiss", `{"reason":"duplicate"}`, http.StatusBadRequest, "", nil},
		{"POST", "/epics/SHOP-1/changes/dismiss", `{"by":"ann","reason":"withdrawn"}`, http.StatusOK,
			"dismiss epic changes SHOP-1 by=ann reason=withdrawn", []string{`"dismissed":[]`}},
		{"POST", "/epics/SHOP-1/changes/dismiss", `{"reason":" "}`, http.StatusBadRequest, "", nil},
		{"PUT", "/epics/SHOP-1/settings", `{"auto_apply":true,"by":"ann"}`, http.StatusOK, "epic settings SHOP-1 auto=true by=ann",
			[]string{`"auto_apply":true`}},
		{"POST", "/epics/SHOP-1/restart", `{"by":"ann"}`, http.StatusOK, "restart epic SHOP-1 by=ann", []string{`"stage":"built"`}},
		{"POST", "/epics/SHOP-1/build", `{"project":"shop","builders":6,"usage_max":0.93,"weekly_cap":0.95,"by":"ann"}`, http.StatusOK,
			"build epic SHOP-1 project=shop builders=6 usage=0.93 weekly=0.95 by=ann", []string{`"stage":"building"`, `"planning":true`, `"to_build":[]`}},
		{"POST", "/epics/NOPE-1/build", `{}`, http.StatusNotFound, "", nil},
		{"POST", "/epics/SHOP-1/build", `{`, http.StatusBadRequest, "", nil},
		{"POST", "/epics/SHOP-1/refresh", "", http.StatusOK, "refresh epic SHOP-1", []string{`"counts_refreshing":true`, `"drafts":[]`}},
		{"POST", "/epics/NOPE-1/refresh", "", http.StatusNotFound, "", nil},
	}
	for _, tt := range tests {
		b := &fakeBackend{}
		a := call(t, newTestServer(t, b), tt.method, tt.path, tt.body)
		if a.code != tt.code || tt.call != "" && b.lastCall() != tt.call {
			t.Errorf("%s %s = %d %s, call %q; want %d, %q", tt.method, tt.path, a.code, a.body, b.lastCall(), tt.code, tt.call)
		}
		for _, s := range tt.has {
			if !strings.Contains(a.body, s) {
				t.Errorf("%s %s = %s; lacks %s", tt.method, tt.path, a.body, s)
			}
		}
	}
	for _, body := range []string{`{"path":"/a.md"}`, `{"epic":"SHOP-1"}`, `{"epic":"SHOP-1","path":"a.md"}`, `{`} {
		b := &fakeBackend{}
		if a := call(t, newTestServer(t, b), "POST", "/epics", body); a.code != http.StatusBadRequest || b.lastCall() != "" {
			t.Errorf("POST /epics %s = %d, call %q; want refused before the backend", body, a.code, b.lastCall())
		}
	}
	if a := call(t, newTestServer(t, &fakeBackend{empty: true}), "GET", "/epics", ""); strings.TrimSpace(a.body) != "[]" {
		t.Errorf("epics none = %q, want an empty list", a.body)
	}
}

func TestClientEpics(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t, &fakeBackend{}, testToken)
	if e, err := c.StartEpic(ctx, EpicRequest{Epic: "SHOP-1", Path: "/p/shop.md"}); err != nil || e.Epic != "SHOP-1" {
		t.Errorf("StartEpic = %+v, %v", e, err)
	}
	if es, err := c.Epics(ctx); err != nil || len(es) != 1 || es[0].Built != 1 {
		t.Errorf("Epics = %+v, %v", es, err)
	}
	if e, err := c.Epic(ctx, "SHOP-1"); err != nil || e.Stage != EpicDraftsReady {
		t.Errorf("Epic = %+v, %v", e, err)
	}
	if a, err := c.ApproveEpic(ctx, "SHOP-1", "ann"); err != nil || a.Approved != 2 {
		t.Errorf("ApproveEpic = %+v, %v", a, err)
	}
	if a, err := c.ApproveEpicChange(ctx, "SHOP-1", 4, "ann"); err != nil || a.Approved != 1 {
		t.Errorf("ApproveEpicChange = %+v, %v", a, err)
	}
	if e, err := c.SetEpicSettings(ctx, "SHOP-1", EpicSettings{AutoApply: true}); err != nil || !e.AutoApply {
		t.Errorf("SetEpicSettings = %+v, %v", e, err)
	}
	if e, err := c.RestartEpic(ctx, "SHOP-1", "ann"); err != nil || e.Stage != EpicBuilt {
		t.Errorf("RestartEpic = %+v, %v", e, err)
	}
}

func TestClientBuildEpic(t *testing.T) {
	c := newTestClient(t, &fakeBackend{}, testToken)
	if e, err := c.BuildEpic(context.Background(), "SHOP-1", EpicBuildOptions{Project: "shop"}); err != nil || !e.Planning {
		t.Errorf("BuildEpic = %+v, %v", e, err)
	}
}

func TestEpicBuildOptions(t *testing.T) {
	if got := (EpicBuildOptions{Project: "shop"}).WithDefaults(); !reflect.DeepEqual(got, EpicBuildOptions{Project: "shop", Builders: 6, UsageMax: 0.93, WeeklyCap: 0.95}) {
		t.Errorf("WithDefaults = %+v, want 6 builders, usage max 0.93, weekly cap 0.95", got)
	}
	if got := (EpicBuildOptions{Builders: 2, UsageMax: 0.5, WeeklyCap: 0.6}).WithDefaults(); got.Builders != 2 || got.UsageMax != 0.5 || got.WeeklyCap != 0.6 {
		t.Errorf("WithDefaults changed options given: %+v", got)
	}
	for _, tc := range []struct {
		o    EpicBuildOptions
		want string
	}{
		{EpicBuildOptions{Project: "shop", Builders: 6, UsageMax: 0.93, WeeklyCap: 0.95}, ""},
		{EpicBuildOptions{Project: " ", Builders: 6, UsageMax: 0.93, WeeklyCap: 0.95}, "project"},
		{EpicBuildOptions{Project: "shop", Builders: 0, UsageMax: 0.93, WeeklyCap: 0.95}, "builders"},
		{EpicBuildOptions{Project: "shop", Builders: 6, UsageMax: 0, WeeklyCap: 0.95}, "usage max"},
		{EpicBuildOptions{Project: "shop", Builders: 6, UsageMax: 0.93, WeeklyCap: 1.2}, "weekly cap"},
		{EpicBuildOptions{Repos: []EpicRepo{{Repo: "web", Project: "web"}}, Builders: 6, UsageMax: 0.93, WeeklyCap: 0.95}, ""},
		{EpicBuildOptions{Repos: []EpicRepo{{Repo: "web", Project: " "}}, Builders: 6, UsageMax: 0.93, WeeklyCap: 0.95}, "web"},
		{EpicBuildOptions{Project: "shop", Repos: []EpicRepo{{Repo: "web", Project: "web"}}, Builders: 6, UsageMax: 0.93, WeeklyCap: 0.95}, "not both"},
	} {
		err := tc.o.Check()
		if tc.want == "" && err != nil || tc.want != "" && (!errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("Check(%+v) = %v, want %q", tc.o, err, tc.want)
		}
	}
}

func TestClientDismissEpicChanges(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t, &fakeBackend{}, testToken)
	if d, err := c.DismissEpicChange(ctx, "SHOP-1", 4, "ann", "duplicate"); err != nil || len(d.Dismissed) != 1 || d.Dismissed[0] != 4 {
		t.Errorf("DismissEpicChange = %+v, %v", d, err)
	}
	if d, err := c.DismissEpicChanges(ctx, "SHOP-1", "ann", "withdrawn"); err != nil || d.Epic != "SHOP-1" {
		t.Errorf("DismissEpicChanges = %+v, %v", d, err)
	}
}

func TestClientRefreshEpic(t *testing.T) {
	c := newTestClient(t, &fakeBackend{}, testToken)
	if e, err := c.RefreshEpic(context.Background(), "SHOP-1"); err != nil || !e.CountsRefreshing {
		t.Errorf("RefreshEpic = %+v, %v", e, err)
	}
}
