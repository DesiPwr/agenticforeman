package app

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Planning an epic again does not read the blocks links an earlier
// run of it wrote for contract waits as blockers, so they never become
// dependencies; a link a person wrote, and one another epic's plan wrote,
// are still read.
func TestPlanningAgainLeavesOutAfmsContractLinks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	earlier := func(epic string, links ...plan.OrderLink) {
		r, err := st.CreateRun(ctx, store.Run{Epic: epic, StartedBy: "naresh", State: store.RunStopped, Repo: "o/r"})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SavePlan(ctx, r.ID, mustJSON(t, plan.Plan{OrderLinks: links})); err != nil {
			t.Fatal(err)
		}
	}
	earlier("XY-4576", plan.OrderLink{Blocker: "XY-4767", Ticket: "XY-4769", Why: "XY-4769 uses the platform.role-grant-gates contract, which XY-4767 writes"})
	earlier("XY-4576", plan.OrderLink{Blocker: "XY-4766", Ticket: "XY-4772", Kind: plan.OrderBuildsOn, Why: "XY-4772 builds on XY-4766's code, which must merge first"})
	earlier("XY-9", plan.OrderLink{Blocker: "XY-4768", Ticket: "XY-4772", Kind: plan.OrderContract, Why: "XY-4772 uses the api contract, which XY-4768 writes"})
	if _, err := st.CreateRun(ctx, store.Run{Epic: "XY-4576", StartedBy: "naresh", State: store.RunStopped, Repo: "o/r"}); err != nil {
		t.Fatal(err)
	}
	set := tracker.ReadySet{Blocked: []tracker.Blocked{
		{Ticket: tracker.Ticket{Key: "XY-4769"}, By: []string{"XY-4767"}},
		{Ticket: tracker.Ticket{Key: "XY-4772"}, By: []string{"XY-4766", "XY-4768", "XY-4771"}},
	}}
	got, err := withoutContractLinks(ctx, st, "XY-4576", set)
	if err != nil {
		t.Fatal(err)
	}
	want := []plan.Ticket{
		{Key: "XY-4769"},
		{Key: "XY-4772", DependsOn: []string{"XY-4766", "XY-4768", "XY-4771"}},
	}
	if tickets := planTickets(got); !reflect.DeepEqual(tickets, want) {
		t.Errorf("planned %+v, want %+v", tickets, want)
	}
}

// A later run of the epic starts with the contract links earlier
// runs of it wrote carried in its plan, so its scheduler does not read
// them back as blockers; another epic's are not carried.
func TestALaterRunCarriesEarlierRunsContractLinks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	old := plan.OrderLink{Blocker: "XY-4767", Ticket: "XY-4769", Why: "XY-4769 uses the platform.role-grant-gates contract, which XY-4767 writes"}
	for epic, links := range map[string][]plan.OrderLink{
		"XY-4576": {old, {Blocker: "XY-4766", Ticket: "XY-4772", Kind: plan.OrderBuildsOn, Why: "XY-4772 builds on XY-4766's code, which must merge first"}},
		"XY-9":    {{Blocker: "XY-4768", Ticket: "XY-4772", Kind: plan.OrderContract, Why: "XY-4772 uses the api contract, which XY-4768 writes"}},
	} {
		r, err := st.CreateRun(ctx, store.Run{Epic: epic, StartedBy: "naresh", State: store.RunStopped, Repo: "o/r"})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SavePlan(ctx, r.ID, mustJSON(t, plan.Plan{OrderLinks: links})); err != nil {
			t.Fatal(err)
		}
	}
	later, err := st.CreateRun(ctx, store.Run{Epic: "XY-4576", StartedBy: "naresh", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Derive(nil, []plan.Ticket{{Key: "XY-4767"}, {Key: "XY-4769"}}, nil)
	if err := st.SavePlan(ctx, later.ID, mustJSON(t, p)); err != nil {
		t.Fatal(err)
	}
	got := withEarlierContractLinks(ctx, st, later, p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if !reflect.DeepEqual(got.EarlierContractLinks, []plan.OrderLink{old}) {
		t.Errorf("carried %+v, want the earlier run's contract link alone", got.EarlierContractLinks)
	}
	if !got.ContractLink("XY-4767", "XY-4769") || got.ContractLink("XY-4766", "XY-4772") || got.ContractLink("XY-4768", "XY-4772") {
		t.Error("the later run's plan should know XY-4767 blocks XY-4769 as afm's contract link, and no other")
	}
	// Saved, so a ticket joining the run, whose joiner reloads the saved
	// plan, keeps them too.
	saved, err := st.GetPlan(ctx, later.ID)
	if err != nil {
		t.Fatal(err)
	}
	back, err := plan.Load(saved.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.EarlierContractLinks, []plan.OrderLink{old}) {
		t.Errorf("saved plan carries %+v, want the earlier run's contract link", back.EarlierContractLinks)
	}
}
