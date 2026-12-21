package conductor

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// a ticket's review waivers go to the worker with its grant, so
// the gate there does not raise a waived finding as must-fix; a ticket with
// none is granted as before.
func TestAGrantCarriesTheTicketsReviewWaivers(t *testing.T) {
	f := newFixture(t, online("ann", 1))
	ctx := context.Background()
	m, err := f.st.MachineByName(ctx, "ann")
	if err != nil {
		t.Fatal(err)
	}
	g, err := f.rw.grant(ctx, m, ticket, workerproto.TaskBuild, hub.RoleBuilder, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if g.Gate.Waivers != nil {
		t.Errorf("waivers = %+v, want none for a ticket with none", g.Gate.Waivers)
	}
	waived := ticket
	waived.Key = "DEV-8"
	if _, err := f.st.AddReviewWaiver(ctx, store.ReviewWaiver{RunID: f.run.ID, TicketKey: waived.Key, File: "ci.yml", Rule: "r",
		Summary: "CI change", Note: "keep it", By: "naresh", Via: "decision 7"}); err != nil {
		t.Fatal(err)
	}
	g, err = f.rw.grant(ctx, m, waived, workerproto.TaskBuild, hub.RoleBuilder, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := workerproto.Waiver{File: "ci.yml", Rule: "r", Summary: "CI change", Note: "keep it", By: "naresh", Via: "decision 7"}
	if len(g.Gate.Waivers) != 1 || g.Gate.Waivers[0] != want {
		t.Errorf("waivers = %+v, want %+v", g.Gate.Waivers, want)
	}
}
