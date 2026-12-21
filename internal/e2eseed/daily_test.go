package e2eseed

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// scenario seeds the named scenarios, in order, into one new store and
// opens it.
func scenario(t *testing.T, names ...string) *store.Store {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	for _, n := range names {
		if err := SeedScenario(ctx, path, "acme/widgets", n); err != nil {
			t.Fatalf("seed %s: %v", n, err)
		}
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// onlyRun is the store's one run and its tickets by key.
func onlyRun(t *testing.T, st *store.Store) (store.Run, map[string]store.Ticket) {
	t.Helper()
	ctx := context.Background()
	runs, err := st.AllRuns(ctx)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v, %v; want one", runs, err)
	}
	tickets, err := st.ListTickets(ctx, runs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]store.Ticket{}
	for _, tk := range tickets {
		byKey[tk.Key] = tk
	}
	return runs[0], byKey
}

// ready is a running run with DEV-2's pull request #2 in review in the
// repo, for the merge flows to make ready or refused by what GitHub says.
func TestTheReadyScenarioLeavesOnePullRequestInReview(t *testing.T) {
	t.Parallel()
	r, tickets := onlyRun(t, scenario(t, "ready"))
	if r.State != store.RunRunning || r.Repo != "acme/widgets" || len(tickets) != 1 {
		t.Fatalf("run = %+v with %+v; want one running run of acme/widgets with one ticket", r, tickets)
	}
	if tk := tickets["DEV-2"]; tk.State != scheduler.StateReview || tk.PR != 2 || tk.Repo != "acme/widgets" || tk.Branch != "afm/dev-2" {
		t.Errorf("DEV-2 = %+v; want #2 in review on afm/dev-2", tk)
	}
}

// blocked plans DEV-1 after DEV-2, each with a pull request in review, so
// DEV-1 merges only once DEV-2 has.
func TestTheBlockedScenarioPlansOneTicketAfterAnother(t *testing.T) {
	t.Parallel()
	st := scenario(t, "blocked")
	r, tickets := onlyRun(t, st)
	if tickets["DEV-1"].PR != 1 || tickets["DEV-2"].PR != 2 || tickets["DEV-1"].State != scheduler.StateReview {
		t.Fatalf("tickets = %+v; want #1 and #2 in review", tickets)
	}
	saved, err := st.GetPlan(context.Background(), r.ID)
	if err != nil || saved.ApprovedAt.IsZero() {
		t.Fatalf("plan = %+v, %v; want it approved", saved, err)
	}
	var p plan.Plan
	if err := json.Unmarshal([]byte(saved.Body), &p); err != nil {
		t.Fatal(err)
	}
	if e, ok := p.Ticket("DEV-1"); !ok || !slices.Equal(e.DependsOn, []string{"DEV-2"}) {
		t.Errorf("DEV-1 in the plan = %+v, %v; want it after DEV-2", e, ok)
	}
}

// question is DEV-1's builder at work, asking the operator a question, so
// a reply reaches it.
func TestTheQuestionScenarioHasABuilderAtWorkAsking(t *testing.T) {
	t.Parallel()
	st := scenario(t, "question")
	r, tickets := onlyRun(t, st)
	if tickets["DEV-1"].State != scheduler.StateBuilding {
		t.Errorf("DEV-1 = %+v; want it building", tickets["DEV-1"])
	}
	msgs, err := st.Inbox(context.Background(), r.ID, "operator")
	if err != nil || len(msgs) != 1 || msgs[0].From != "builder-DEV-1" || msgs[0].Kind != store.KindQuestion {
		t.Errorf("operator's inbox = %+v, %v; want builder-DEV-1's question", msgs, err)
	}
}

// disk-healthy samples plenty of space; disk-low then samples little, in
// the same run.
func TestTheDiskScenariosSampleHealthyThenLowSpace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := scenario(t, "disk-healthy", "disk-low")
	r, _ := onlyRun(t, st)
	evs, err := st.ListKindEvents(ctx, r.ID, resources.EventSampled)
	if err != nil || len(evs) != 2 {
		t.Fatalf("samples = %+v, %v; want two", evs, err)
	}
	var healthy, low resources.Sample
	if json.Unmarshal([]byte(evs[0].Body), &healthy) != nil || json.Unmarshal([]byte(evs[1].Body), &low) != nil {
		t.Fatal("a sample does not read")
	}
	if healthy.Machine.Disk == nil || low.Machine.Disk == nil || healthy.Machine.Disk.HostFree <= low.Machine.Disk.HostFree {
		t.Errorf("samples = %+v then %+v; want plenty of disk, then little", healthy.Machine.Disk, low.Machine.Disk)
	}
}

func TestAnUnknownScenarioIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	if err := SeedScenario(ctx, path, "acme/widgets", "nonesuch"); err == nil {
		t.Error("seeding an unknown scenario succeeded")
	}
	if err := SeedScenario(ctx, "", "acme/widgets", "ready"); err == nil {
		t.Error("seeding no store succeeded")
	}
	if err := SeedScenario(ctx, path, "acme/widgets", "disk-low"); err == nil {
		t.Error("disk-low with no disk run before it succeeded")
	}
}
