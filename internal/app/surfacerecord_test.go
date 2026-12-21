package app

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// claimFixture is the merge fixture whose approved plan has DEV-28
// produce three surfaces, and whose pull request #8 touched one of them
// and a file under none.
func claimFixture(t *testing.T) *backendFixture {
	t.Helper()
	f := mergeFixture(t)
	ctx := context.Background()
	p := plan.Derive([]plan.Surface{
		{Name: "routes", Paths: []string{"src/routes/**"}, Design: true},
		{Name: "api-client", Paths: []string{"src/api/**"}, Design: true},
		{Name: "theme", Paths: []string{"src/theme/**"}, Design: true},
	}, []plan.Ticket{{Key: "DEV-28", Produces: []string{"routes", "api-client", "theme"}}, {Key: "DEV-31"}}, nil)
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SavePlan(ctx, f.run.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if err := f.st.ApprovePlan(ctx, f.run.ID, "n"); err != nil {
		t.Fatal(err)
	}
	f.prs.set(func(p *fakePRs) { p.files = map[int][]string{8: {"src/routes/a.ts", "src/hooks/useX.ts"}} })
	return f
}

// After a merge afm records the ticket's planned surfaces against the
// files its pull request changed; the repo's accuracy is read from the
// API, and the next plan of the repo learns from the record.
func TestAMergeRecordsClaimsAgainstFilesAndTheRepoAccuracyIsRead(t *testing.T) {
	t.Parallel()
	f := claimFixture(t)
	ctx := context.Background()
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	got, err := f.b.SurfaceAccuracy(ctx, f.run.Repo)
	if err != nil {
		t.Fatal(err)
	}
	if got.Claims != 3 || got.Touched != 1 || len(got.Records) != 1 {
		t.Fatalf("accuracy = %+v, want 1 of 3 claims touched, from one merge", got)
	}
	r := got.Records[0]
	if r.Ticket != "DEV-28" || r.PR != 8 || !slices.Equal(r.Untouched, []string{"api-client", "theme"}) ||
		!slices.Equal(r.Unmapped, []string{"src/hooks/useX.ts"}) {
		t.Errorf("record = %+v", r)
	}
	if got.Accuracy < 0.33 || got.Accuracy > 0.34 {
		t.Errorf("accuracy = %v, want a third", got.Accuracy)
	}

	record, err := surfaceRecord(ctx, f.st, f.run.Repo, 0)
	if err != nil || len(record) != 1 {
		t.Fatalf("record for the next plan = %+v, %v", record, err)
	}
	learned := plan.LearnSurfaces([]plan.Surface{{Name: "api-client", Paths: []string{"src/api/**"}, Design: true}}, record)
	if len(learned) != 2 || !learned[0].Unheld || learned[1].Name != "src/hooks" {
		t.Errorf("learned = %+v, want api-client unheld and src/hooks added", learned)
	}
}

// A repo with no merge recorded has no claims and an accuracy of zero.
func TestARepoWithNoRecordHasNoAccuracy(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	got, err := f.b.SurfaceAccuracy(context.Background(), "o/none")
	if err != nil || got.Claims != 0 || got.Accuracy != 0 || got.Records == nil {
		t.Errorf("accuracy = %+v, %v; want none, with an empty record", got, err)
	}
}
