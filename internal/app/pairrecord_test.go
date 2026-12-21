package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// pairRun is a run whose plan held P-1 and P-2 apart on a migration order
// they never both touched, and let P-3 and P-4 build together on the web
// surface, where P-4's base update conflicted in a file P-3 changed.
func pairRun() (plan.Plan, []store.Event) {
	p := plan.Derive([]plan.Surface{
		{Name: "db", Paths: []string{"db/**"}, Owner: "db"},
		{Name: "web", Paths: []string{"web/**"}},
	}, []plan.Ticket{
		{Key: "P-1", Produces: []string{"db"}},
		{Key: "P-2", Produces: []string{"db"}},
		{Key: "P-3", Produces: []string{"web"}},
		{Key: "P-4", Produces: []string{"web"}},
	}, nil)
	files := func(key string, fs ...string) store.Event {
		b, _ := json.Marshal(scheduler.PRFilesBody{Files: fs})
		return store.Event{Kind: scheduler.EventPRFiles, Subject: key, Body: string(b)}
	}
	merged, _ := json.Marshal(scheduler.BaseMerge{Merge: 1, Base: "main", Conflicts: []string{"web/page.ts"}, Reviewed: true})
	return p, []store.Event{
		files("P-1", "db/0001.sql"),
		files("P-2", "db/0002.sql"),
		files("P-3", "web/page.ts"),
		files("P-4", "web/page.ts", "web/menu.ts"),
		{Kind: scheduler.EventBaseMerged, Subject: "P-4", Body: string(merged)},
	}
}

// The run report shows, after the run, the held pairs and whether their
// changes overlapped, and the free pairs and whether they conflicted.
func TestTheRunReportShowsHeldPairsAndFreePairs(t *testing.T) {
	t.Parallel()
	p, evs := pairRun()
	rep := buildReport(reportInput{run: store.Run{ID: 3, State: "finished", StartedAt: reportStart}, events: evs, plan: &p}, reportStart.Add(time.Hour))
	if len(rep.Pairs) != 2 {
		t.Fatalf("pairs = %+v, want the held pair and the free pair", rep.Pairs)
	}
	for _, want := range []string{"P-1 and P-2 on db: never overlapped", "P-3 and P-4: conflicted in web/page.ts, resolved"} {
		if !strings.Contains(rep.Text, want) || !strings.Contains(rep.Markdown, want) {
			t.Errorf("report lacks %q:\n%s", want, rep.Text)
		}
	}
}

// endedPairRun records a finished run of repo with plan p and events evs.
func endedPairRun(t *testing.T, st *store.Store, repo string, p plan.Plan, evs []store.Event) store.Run {
	t.Helper()
	ctx := context.Background()
	r, err := st.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "n", State: "finished", Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(p)
	if err := st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		e.RunID = r.ID
		if _, err := st.AppendEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// The next plan of the repo reads earlier runs' records: a hold that never
// paid off is dropped, and a missed clash becomes one.
func TestTheNextPlanReadsEarlierRunsRecords(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	p, evs := pairRun()
	earlier := endedPairRun(t, st, "o/r", p, evs)
	endedPairRun(t, st, "o/other", p, evs) // another repo's run teaches this one nothing
	next, err := st.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "n", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	record, err := earlierRecord(ctx, st, next)
	if err != nil {
		t.Fatal(err)
	}
	if len(record) != 2 || record[0].Run != earlier.ID {
		t.Fatalf("record = %+v, want run %d's two pairs only", record, earlier.ID)
	}
	learned := plan.Learn(p.Surfaces, record)
	if learned[0].Exclusive() || !learned[1].Exclusive() {
		t.Errorf("surfaces = %+v, want db's hold dropped and web held", learned)
	}
}
