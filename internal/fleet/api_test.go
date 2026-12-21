package fleet

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// The presence list shows each approved machine's state, since when and
// why, and where each ticket taken back from it builds now; machines that
// never joined are left out.
func TestThePresenceListSaysSinceWhenAndWhereTheWorkWent(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	if _, err := r.st.CreateMachine(r.ctx, store.Machine{Name: "eve", State: store.MachineDeclined}); err != nil {
		t.Fatal(err)
	}
	bob, err := r.st.CreateMachine(r.ctx, store.Machine{Name: "bob-mini", State: store.MachineApproved})
	if err != nil {
		t.Fatal(err)
	}
	l := r.grant("DEV-1")
	r.checkIn(l.ID)
	r.clock.Add(DefaultTimeout + time.Second)
	r.sweep()
	if _, err := r.w.CheckIn(r.ctx, workerproto.Heartbeat{Machine: bob.Name}); err != nil {
		t.Fatal(err)
	}
	where := func(_ context.Context, run int64, ticket string) string {
		if run == r.run && ticket == "DEV-1" {
			return "conductor"
		}
		return ""
	}
	ps, err := API{W: r.w, Where: where}.Presence(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0].Machine != "ann-mbp" || ps[1].Machine != "bob-mini" {
		t.Fatalf("presence = %+v; want ann-mbp and bob-mini", ps)
	}
	ann := ps[0]
	if ann.State != store.MachineOffline || ann.Since.IsZero() || ann.Why == "" ||
		len(ann.Work) != 1 || ann.Work[0] != (api.MovedWork{Ticket: "DEV-1", Run: r.run, To: "conductor"}) {
		t.Errorf("ann-mbp = %+v; want offline since when and why, DEV-1 moved to the conductor", ann)
	}
	if b := ps[1]; b.State != store.MachineOnline || b.Since.IsZero() || len(b.Work) != 0 {
		t.Errorf("bob-mini = %+v; want online since its check-in, with no moved work", b)
	}
}

// A refusal is the API's conflict.
func TestTheAPIAnswersARefusalAsAConflict(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	if _, err := r.st.CreateMachine(r.ctx, store.Machine{Name: "eve", State: store.MachineDeclined}); err != nil {
		t.Fatal(err)
	}
	a := API{W: r.w}
	if _, err := a.CheckIn(r.ctx, workerproto.Heartbeat{Machine: "eve"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("CheckIn: %v; want a conflict", err)
	}
	if err := a.Away(r.ctx, workerproto.GoingAway{Machine: "eve"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("Away: %v; want a conflict", err)
	}
	if err := a.SelfTest(r.ctx, workerproto.SelfTest{Machine: "eve"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("SelfTest: %v; want a conflict", err)
	}
}
