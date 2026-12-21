package e2eseed

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func seeded(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	if err := Seed(ctx, path, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// The seed leaves a running, a stopped and a finished run, each with what
// raises its items.
func TestSeedLeavesEachRunWithItsTickets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := seeded(t)
	runs, err := st.AllRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"Seeded": {"DEV-101", "DEV-103"}, "Earlier": {"DEV-102"}, "Circle": {"DEV-107", "DEV-108"}, "Gizmos": {"DEV-109"}, "Drafts": {"DEV-110"}, "Done": {"DEV-104"}}
	if len(runs) != len(want) {
		t.Fatalf("runs = %+v, want %d", runs, len(want))
	}
	for _, r := range runs {
		tickets, err := st.ListTickets(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, tk := range tickets {
			keys = append(keys, tk.Key)
		}
		slices.Sort(keys)
		// Gizmos is in a repo of its own, so its pull request has a merge
		// line to itself.
		repo := map[string]string{"Gizmos": "acme/gizmos", "Drafts": "acme/drafts"}[r.Epic]
		if repo == "" {
			repo = "acme/widgets"
		}
		if !slices.Equal(keys, want[r.Epic]) || r.Repo != repo {
			t.Errorf("run %s in %s has %v, want %v in %s", r.Epic, r.Repo, keys, want[r.Epic], repo)
		}
	}
}

// The seeded run is over its usage limit, asks the operator a question and
// says something, and the finished run's answer was never applied.
func TestSeedLeavesTheAsksAndLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := seeded(t)
	running, err := st.ListRuns(ctx, store.RunRunning)
	running = slices.DeleteFunc(running, func(r store.Run) bool { return r.Epic != "Seeded" })
	if err != nil || len(running) != 1 || running[0].UsageMax != 0.05 {
		t.Fatalf("running = %+v, %v; want the seeded run limited to 5%%", running, err)
	}
	msgs, err := st.Inbox(ctx, running[0].ID, "operator")
	if err != nil || len(msgs) != 2 {
		t.Errorf("messages = %+v, %v; want a question and a message", msgs, err)
	}
	byQuestion := map[string]store.PersonDecision{}
	for id := int64(1); id <= 2; id++ {
		d, err := st.PersonDecisionByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		byQuestion[d.Question] = d
	}
	if d := byQuestion["Keep the widget sizes?"]; d.Answer != 1 || !d.AppliedAt.IsZero() {
		t.Errorf("finished run's decision = %+v; want it answered and not applied", d)
	}
	// An open one in the running run, for answering with the option afm
	// does not recommend.
	if d := byQuestion["Which widget size is the default?"]; d.RunID != running[0].ID || d.Answer != 0 || d.Recommended != 1 || len(d.Options) != 2 {
		t.Errorf("running run's decision = %+v; want it open, two options, the first recommended", d)
	}
}

// The Circle run's merge order waits in a circle: by its approved plan
// DEV-107 merges after DEV-108, which is held until DEV-107 merges. Only
// a person merging DEV-107 ahead of its order breaks it. It is
// running, as afm reads the pull requests of running runs.
func TestSeedLeavesACircularWait(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := seeded(t)
	running, err := st.ListRuns(ctx, store.RunRunning)
	running = slices.DeleteFunc(running, func(r store.Run) bool { return r.Epic != "Circle" })
	if err != nil || len(running) != 1 {
		t.Fatalf("running = %+v, %v; want the Circle run", running, err)
	}
	circle := running[0]
	p, err := st.GetPlan(ctx, circle.ID)
	if err != nil || p.ApprovedAt.IsZero() {
		t.Fatalf("plan = %+v, %v; want it approved", p, err)
	}
	var body plan.Plan
	if err := json.Unmarshal([]byte(p.Body), &body); err != nil {
		t.Fatal(err)
	}
	if e, ok := body.Ticket("DEV-107"); !ok || !slices.Equal(e.DependsOn, []string{"DEV-108"}) {
		t.Errorf("DEV-107 in the plan = %+v, %v; want it after DEV-108", e, ok)
	}
	tickets, err := st.ListTickets(ctx, circle.ID)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]store.Ticket{}
	for _, tk := range tickets {
		byKey[tk.Key] = tk
	}
	if tk := byKey["DEV-107"]; tk.State != scheduler.StateReview || tk.PR != 107 {
		t.Errorf("DEV-107 = %+v; want pull request #107 in review", tk)
	}
	if tk := byKey["DEV-108"]; tk.State != scheduler.StateHeld || tk.Waits != "held until DEV-107 merges" {
		t.Errorf("DEV-108 = %+v; want it held until DEV-107 merges", tk)
	}
}

// The Drafts run's DEV-110 is a draft afm already found stuck on its head,
// so its read raises a stuck item, and the seeded run watches a staging
// base, whose cancelled CI raises a base_cancelled item.
func TestSeedLeavesAStuckDraftAndAWatchedStagingBase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := seeded(t)
	runs, err := st.AllRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byEpic := map[string]store.Run{}
	for _, r := range runs {
		byEpic[r.Epic] = r
	}
	waits, err := st.PRWaits(ctx, byEpic["Drafts"].ID)
	if err != nil {
		t.Fatal(err)
	}
	if w := waits["DEV-110"]; w.Kind != store.PRWaitStuck || w.PR != 110 || w.Head != "h110" || !w.Read.Draft {
		t.Errorf("DEV-110's wait = %+v; want a stuck draft #110 at h110", w)
	}
	evs, err := st.ListKindEvents(ctx, byEpic["Seeded"].ID, "base_watched")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(evs, func(e store.Event) bool { return e.Body == `{"base":"staging","repo":"acme/widgets"}` }) {
		t.Errorf("watched bases = %+v; want staging", evs)
	}
}

func TestSeedNeedsAStoreAndARepo(t *testing.T) {
	t.Parallel()
	if err := Seed(context.Background(), "", "acme/widgets"); err == nil {
		t.Error("seeding no store succeeded")
	}
}
