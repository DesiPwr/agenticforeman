package plan

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// peekRunner is a fakeRunner that reads the plan's progress before each
// turn, as the plan page would while the architect works.
type peekRunner struct {
	*fakeRunner
	st    *store.Store
	runID int64
	seen  []Progress
}

func (p *peekRunner) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	pr, err := ReadProgress(ctx, p.st, p.runID)
	if err != nil {
		return runtime.Result{}, err
	}
	p.seen = append(p.seen, pr)
	return p.fakeRunner.Start(ctx, req)
}

// While the architect plans, the progress says how many tickets are planned
// of the total, what it is asking now, and each ticket planned so far.
func TestPlanProgressIsReadableMidPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	rt := &peekRunner{fakeRunner: &fakeRunner{replies: []string{invoiceSurfaces, classify("consumes", "M"), classify("produces", "L"), classify("consumes", "S")}},
		st: st, runID: r.ID}
	if _, err := newPlanner(t, st, r.ID, rt, repo).Plan(ctx, samplePlanTickets()); err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(rt.seen) != 4 {
		t.Fatalf("%d turns seen, want 4", len(rt.seen))
	}
	first := rt.seen[0]
	if first.Total != 3 || first.Planned != 0 || first.Question == "" || len(first.Tickets) != 0 {
		t.Errorf("before the surface map: %+v; want 0 of 3 with a question", first)
	}
	third := rt.seen[2]
	if third.Total != 3 || third.Planned != 1 || !strings.Contains(third.Question, "BILL-12") {
		t.Errorf("before BILL-12 is classified: %+v; want 1 of 3, asking about BILL-12", third)
	}
	if len(third.Tickets) != 1 || third.Tickets[0].Key != "BILL-13" || third.Tickets[0].Size != SizeM ||
		!slices.Equal(third.Tickets[0].Consumes, []string{"billing.invoice-api"}) || third.Tickets[0].At.IsZero() {
		t.Errorf("planned so far = %+v; want BILL-13, size M, consuming the invoice API", third.Tickets)
	}
	done, err := ReadProgress(ctx, st, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.Planned != 3 || done.Total != 3 || done.Question != "" {
		t.Errorf("after planning: %+v; want 3 of 3, asking nothing", done)
	}
	if got := done.Tickets[1]; got.Key != "BILL-12" || !slices.Equal(got.Produces, []string{"billing.invoice-api"}) || got.Size != SizeL {
		t.Errorf("BILL-12 planned as %+v", got)
	}
}

// A run nobody planned yet has no progress, and reads as zero.
func TestPlanProgressOfARunNotPlanned(t *testing.T) {
	t.Parallel()
	st, r := openStore(t)
	pr, err := ReadProgress(context.Background(), st, r.ID)
	if err != nil || pr.Total != 0 || pr.Planned != 0 || pr.Question != "" || len(pr.Tickets) != 0 {
		t.Errorf("ReadProgress = %+v, %v; want nothing", pr, err)
	}
}
