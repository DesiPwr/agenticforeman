package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// orderLinker keeps links as Linear does, failing those in fail.
type orderLinker struct {
	links []string
	fail  map[string]bool
}

func (l *orderLinker) Link(_ context.Context, from, to string, kind tracker.LinkKind) error {
	link := fmt.Sprintf("%s %s %s", from, kind, to)
	if l.fail[link] {
		return errors.New("HTTP 500")
	}
	if !slices.Contains(l.links, link) {
		l.links = append(l.links, link)
	}
	return nil
}

// approvedOrderPlan saves and approves a plan in which DEV-2 uses the api
// contract DEV-1 writes, DEV-3 and DEV-4 share a table in no order, and
// DEV-6 builds on DEV-5's code while the tracker has DEV-6 blocking DEV-5,
// and DEV-8 builds on DEV-7's code.
func approvedOrderPlan(t *testing.T, st *store.Store) (store.Run, plan.Plan) {
	t.Helper()
	ctx := context.Background()
	r, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Derive([]plan.Surface{{Name: "api", Contract: "docs/api.md"}, {Name: "table"}}, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"api"}},
		{Key: "DEV-2", Consumes: []string{"api"}},
		{Key: "DEV-3", Produces: []string{"table"}},
		{Key: "DEV-4", Produces: []string{"table"}},
		{Key: "DEV-5", DependsOn: []string{"DEV-6"}},
		{Key: "DEV-6", BuildsOn: []string{"DEV-5"}},
		{Key: "DEV-7"},
		{Key: "DEV-8", BuildsOn: []string{"DEV-7"}},
	}, nil)
	if err := st.SavePlan(ctx, r.ID, mustJSON(t, p)); err != nil {
		t.Fatal(err)
	}
	if err := st.ApprovePlan(ctx, r.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	return r, p
}

// When an approved plan's run starts, a ticket building on
// another's code gains one tracker blocks link, a contract wait
// and the conflict set none, and the tracker
// link running against the plan's order is reported, not reversed. The
// saved plan keeps what was written, so the plan page lists it, and a
// continue writes nothing again.
func TestARunStartWritesTheInferredOrderAsBlocksLinks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	r, p := approvedOrderPlan(t, st)
	lk := &orderLinker{links: []string{"DEV-6 blocks DEV-5"}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	got := linkOrder(ctx, st, r.ID, p, lk, log)
	if want := []string{"DEV-6 blocks DEV-5", "DEV-7 blocks DEV-8"}; !slices.Equal(lk.links, want) {
		t.Errorf("tracker links = %q, want %q: one for DEV-8, none for the contract wait or the conflict set, never DEV-5 blocks DEV-6", lk.links, want)
	}
	saved, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := plan.Load(saved.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !sp.OrderLinked || !got.OrderLinked || !saved.Approved() {
		t.Errorf("order linked: saved %v, returned %v, approval kept %v; want all true", sp.OrderLinked, got.OrderLinked, saved.Approved())
	}
	v := planView(sp, nil)
	wantLinks := []api.PlanOrderLink{{Link: "DEV-7 blocks DEV-8", Why: "DEV-8 builds on DEV-7's code, which must merge first"}}
	if !slices.Equal(v.OrderLinks, wantLinks) {
		t.Errorf("plan page links = %+v, want %+v", v.OrderLinks, wantLinks)
	}
	wantDisagree := []string{"The plan has DEV-6 wait for DEV-5 (DEV-6 builds on DEV-5's code, which must merge first), but the tracker has DEV-6 blocks DEV-5; afm left the tracker link as it is"}
	if !slices.Equal(v.OrderDisagrees, wantDisagree) {
		t.Errorf("plan page disagreements = %q, want %q", v.OrderDisagrees, wantDisagree)
	}
	again := &orderLinker{}
	linkOrder(ctx, st, r.ID, sp, again, log)
	if len(again.links) != 0 {
		t.Errorf("a continue wrote %q again, want nothing", again.links)
	}
}

// A link the tracker refused is shown with why, and tried again when the
// run continues.
func TestAFailedOrderLinkIsShownAndTriedAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	r, p := approvedOrderPlan(t, st)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	got := linkOrder(ctx, st, r.ID, p, &orderLinker{fail: map[string]bool{"DEV-7 blocks DEV-8": true}}, log)
	if got.OrderLinked {
		t.Error("order linked with a link failed, want it tried again")
	}
	v := planView(got, nil)
	if len(v.OrderLinks) != 1 || v.OrderLinks[0].Error != "HTTP 500" {
		t.Errorf("plan page links = %+v, want DEV-7 blocks DEV-8 with its error", v.OrderLinks)
	}
	again := &orderLinker{}
	if linkOrder(ctx, st, r.ID, got, again, log); !slices.Equal(again.links, []string{"DEV-7 blocks DEV-8"}) {
		t.Errorf("the continue wrote %q, want DEV-7 blocks DEV-8", again.links)
	}
}

// A run whose plan has contract waits only writes no tracker
// blocks link: each consumer waits for its contract to be frozen, which a
// blocks link would turn into a wait for the writer to merge.
func TestAPlanOfContractWaitsOnlyWritesNoBlocksLink(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	r, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Derive([]plan.Surface{{Name: "api", Contract: "docs/api.md"}, {Name: "grants", Contract: "docs/grants.md"}}, []plan.Ticket{
		{Key: "XY-4767", Produces: []string{"api", "grants"}},
		{Key: "XY-4769", Consumes: []string{"api", "grants"}},
		{Key: "XY-4772", Consumes: []string{"grants"}},
	}, nil)
	if err := st.SavePlan(ctx, r.ID, mustJSON(t, p)); err != nil {
		t.Fatal(err)
	}
	lk := &orderLinker{}
	got := linkOrder(ctx, st, r.ID, p, lk, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if len(lk.links) != 0 || len(got.OrderLinks) != 0 || !got.OrderLinked {
		t.Errorf("tracker links %q, recorded %+v, order linked %v; want none written and the order linked", lk.links, got.OrderLinks, got.OrderLinked)
	}
}
