package link

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// judges says the same of every machine a pinned ticket asks about.
type judges string

func (judges) Place(context.Context, tracker.Ticket) (scheduler.Place, error) {
	return scheduler.Place{Machine: scheduler.Conductor}, nil
}

func (j judges) MayTake(context.Context, tracker.Ticket, scheduler.Room, string) (string, error) {
	return string(j), nil
}

// A machine a ticket is pinned to may take it only on the conductor's
// versions, as placement would send it there; one on them is
// judged by the placement within.
func TestOnVersionsJudgesAPinnedMachineByItsVersions(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	for _, m := range []store.Machine{{Name: "ann-mbp", State: store.MachineOnline, AFMVersion: "v2", PackVersion: "p2"},
		{Name: "bo-mini", State: store.MachineOnline, AFMVersion: "v1", PackVersion: "p2"}} {
		if _, err := st.CreateMachine(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	v := func() Versions { return Versions{AFM: "v2", Pack: "p2"} }
	for _, tt := range []struct {
		next    scheduler.Placement
		machine string
		want    string
	}{
		{judges(""), "ann-mbp", ""},
		{judges("it has no free slot"), "ann-mbp", "no free slot"},
		{judges(""), "bo-mini", "updates itself to v2"},
		{judges(""), scheduler.Conductor, ""},
		{fixedPlace("ann-mbp"), "ann-mbp", ""},
	} {
		why, err := OnVersions{Next: tt.next, Machines: st, Versions: v}.MayTake(ctx, ticket("DEV-1"), scheduler.Room{}, tt.machine)
		if err != nil || (tt.want == "") != (why == "") || !strings.Contains(why, tt.want) {
			t.Errorf("%s: why = %q, %v; want %q", tt.machine, why, err, tt.want)
		}
	}
	if _, err := (OnVersions{Next: judges(""), Machines: st, Versions: v}).MayTake(ctx, ticket("DEV-1"), scheduler.Room{}, "ghost"); err == nil {
		t.Error("an unknown machine was judged; want an error")
	}
}
