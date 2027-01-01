package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// orderedWorkers are fakeWorkers that keep each ticket's work order.
type orderedWorkers struct {
	*fakeWorkers
	orders map[string]WorkOrder
}

func (o *orderedWorkers) BuildOrdered(ctx context.Context, machine string, t tracker.Ticket, wo WorkOrder) (github.PR, error) {
	o.mu.Lock()
	o.orders[t.Key] = wo
	o.mu.Unlock()
	return o.Build(ctx, machine, t)
}

// A ticket built on a worker is handed its part of the approved
// plan (the surfaces it produces and consumes, and their paths) and the
// brief the conductor's own builder would get, asking it to write the
// contract of a surface others wait on first.
func TestAWorkerBuildIsHandedItsPartOfThePlanAndItsContracts(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-9": store.RelConsumes})
	s := r.scheduler(t, 1)
	s.d.Plan = plan.Plan{
		Surfaces: []plan.Surface{{Name: "api", Paths: []string{"api/"}}, {Name: "db", Paths: []string{"db/", "migrations/"}}, {Name: "ui", Paths: []string{"web/"}}},
		Tickets:  []plan.Entry{{Ticket: plan.Ticket{Key: "DEV-1", Produces: []string{"api"}, Consumes: []string{"db"}}}},
	}
	key := "DEV-1"
	o, err := s.workOrder(context.Background(), tracker.Ticket{Key: key})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(o.Produces, []string{"api"}) || !slices.Equal(o.Consumes, []string{"db"}) {
		t.Errorf("produces %v, consumes %v; want [api] and [db]", o.Produces, o.Consumes)
	}
	if !slices.Equal(o.Surfaces, []string{"api/", "db/", "migrations/"}) {
		t.Errorf("surfaces = %v; want the paths of api and db", o.Surfaces)
	}
	b := o.Brief(key, "afm/work-branch", "")
	if !strings.Contains(b, "contract_propose") || !strings.Contains(b, "- api (api/): no contract file") || !strings.Contains(b, "afm/work-branch") {
		t.Errorf("brief does not ask for api's contract first on its branch:\n%s", b)
	}
}

// A work order names the repo the plan builds its ticket in, so a worker
// is granted that repo's; one in the run's own names none.
func TestAWorkOrderNamesTheTicketsRepo(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	s.cfg.TicketRepos = map[string]string{"DEV-2": "acme/api"}
	for key, want := range map[string]string{"DEV-1": "", "DEV-2": "acme/api"} {
		o, err := s.workOrder(context.Background(), tracker.Ticket{Key: key})
		if err != nil || o.Repo != want {
			t.Errorf("%s: repo %q, %v; want %q", key, o.Repo, err, want)
		}
	}
}

// Workers that take a work order are built on through BuildOrdered, so
// the order reaches the worker; those that do not, through Build.
func TestTheSchedulerHandsWorkersThatTakeOneTheirWorkOrder(t *testing.T) {
	t.Parallel()
	r, fw := workerRig(t, 2, map[string]int{"ann-mbp": 1})
	w := &orderedWorkers{fakeWorkers: fw, orders: map[string]WorkOrder{}}
	r.workers = w
	done := runAsync(context.Background(), r.scheduler(t, 1))
	started(t, r)
	key := workerStarted(t, fw)
	close(r.builder.release)
	close(fw.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if _, ok := w.orders[key]; !ok {
		t.Errorf("%s was built on a worker with no work order", key)
	}
}
