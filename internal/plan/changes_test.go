package plan

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// changeOn freezes store.api v1 and has DEV-50 ask to change it.
func changeOn(t *testing.T, st *store.Store, runID int64) ChangeRequest {
	t.Helper()
	ctx := context.Background()
	p := propose(t, st, runID)
	if err := st.FreezeContract(ctx, runID, "store.api", p.Contract.Version); err != nil {
		t.Fatal(err)
	}
	c, err := st.RequestContractChange(ctx, store.ContractChange{RunID: runID, Surface: "store.api", TicketKey: "DEV-50",
		Agent: hub.BuilderName("DEV-50"), FromVersion: 1, Change: "return the version frozen", Reason: "status shows it"})
	if err != nil {
		t.Fatal(err)
	}
	return ChangeRequest{Change: c, Ticket: Ticket{Key: "DEV-50", Title: "Status shows frozen contracts"},
		Consumers: []Ticket{{Key: "DEV-50", Title: "Status shows frozen contracts"}}}
}

func TestChangeRequestIsRefusedWithAnAlternative(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	cr := changeOn(t, st, runID)
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
		return [][2]string{{"contract_change_decide", fmt.Sprintf(`{"request":%d,"accept":false,"reason":"read it with FrozenContract instead"}`, cr.Change.ID)}}, "Reason: no change needed."
	}}
	ru, err := newArchitect(t, st, runID, rt).DecideChange(ctx, cr)
	if err != nil {
		t.Fatal(err)
	}
	if ru.Decision != RulingRefused || ru.ByConductor || ru.Reason != "read it with FrozenContract instead" {
		t.Errorf("ruling = %+v, want refused with the alternative", ru)
	}
	p := rt.reqs[0].Prompt
	for _, want := range []string{fmt.Sprintf("request %d", cr.Change.ID), "return the version frozen", "status shows it",
		"FreezeContract(run, surface, version) error", "contract_change_decide"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
	if got := inboxOf(t, st, runID, hub.BuilderName("DEV-50")); !strings.Contains(got, "refused") || !strings.Contains(got, "FrozenContract instead") {
		t.Errorf("asker's inbox = %q, want the refusal and the alternative", got)
	}
	ds, _ := st.ListDecisions(ctx, runID)
	if len(ds) != 1 || ds[0].Kind != store.DecisionChange || ds[0].Answer != "refused" {
		t.Errorf("decisions = %+v, want the refusal recorded", ds)
	}
}

func TestChangeRequestIsAcceptedWithANewVersion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	cr := changeOn(t, st, runID)
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
		return [][2]string{{"contract_change_decide", fmt.Sprintf(`{"request":%d,"accept":true,"reason":"cheap","text":"FreezeContract(run, surface, version) (int, error)"}`, cr.Change.ID)}}, "Reason: cheap."
	}}
	ru, err := newArchitect(t, st, runID, rt).DecideChange(ctx, cr)
	if err != nil {
		t.Fatal(err)
	}
	if ru.Decision != RulingAccepted || ru.Reason != "cheap" {
		t.Errorf("ruling = %+v, want accepted", ru)
	}
	if got := inboxOf(t, st, runID, hub.BuilderName("DEV-50")); !strings.Contains(got, "accepted") || !strings.Contains(got, "v2") {
		t.Errorf("asker's inbox = %q, want the acceptance naming v2", got)
	}
	ds, _ := st.ListDecisions(ctx, runID)
	if len(ds) != 1 || ds[0].Kind != store.DecisionChange || ds[0].Answer != "accepted v2" {
		t.Errorf("decisions = %+v, want the acceptance recorded", ds)
	}
}

func TestUndecidedChangeRequestIsTriedOnceMoreThenRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	cr := changeOn(t, st, runID)
	rt := &hubRunner{st: st, run: runID}
	ru, err := newArchitect(t, st, runID, rt).DecideChange(ctx, cr)
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.reqs) != 2 || ru.Decision != RulingRefused || !ru.ByConductor {
		t.Errorf("turns = %d, ruling = %+v; want two turns, then refused by the conductor", len(rt.reqs), ru)
	}
	c, err := st.ContractChangeByID(ctx, runID, cr.Change.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != store.ChangeRefused || !strings.Contains(c.Decision, "did not decide") {
		t.Errorf("request = %+v, want refused with why", c)
	}
	evs, _ := st.ListSubjectEvents(ctx, runID, "DEV-50", hub.EventContractChangeRefused)
	if len(evs) != 1 || !strings.Contains(evs[0].Body, `"by_conductor":true`) {
		t.Errorf("refused events = %+v, want one by the conductor", evs)
	}
	if got := inboxOf(t, st, runID, hub.BuilderName("DEV-50")); !strings.Contains(got, "refused") {
		t.Errorf("asker's inbox = %q, want word of the refusal", got)
	}
}
