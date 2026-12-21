package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// judgesAll says the same of every machine a pinned ticket asks about.
type judgesAll string

func (judgesAll) Place(context.Context, tracker.Ticket) (scheduler.Place, error) {
	return scheduler.Place{Machine: scheduler.Conductor}, nil
}

func (j judgesAll) MayTake(context.Context, tracker.Ticket, scheduler.Room, string) (string, error) {
	return string(j), nil
}

// A worker a ticket is pinned to may take it only when the fleet allows it
// the ticket's repo, as placement would; one allowed is judged
// by the placement within, and the conductor by that alone.
func TestTheFleetPlacementJudgesAPinnedMachine(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, err := st.CreateMachine(ctx, store.Machine{Name: "box", State: store.MachineOnline, Servers: []string{"main"},
		SlotsAllowed: 1, ReposAllowed: []string{"o/api"}}); err != nil {
		t.Fatal(err)
	}
	repoOf := func(k string) string {
		if k == "DEV-2" {
			return "o/web"
		}
		return "o/api"
	}
	placer := fleet.Placer{Store: st, Server: "main"}
	for _, tt := range []struct {
		next    scheduler.Placement
		key     string
		machine string
		want    string
	}{
		{judgesAll(""), "DEV-1", "box", ""},
		{judgesAll(""), "DEV-2", "box", "may not take a ticket in o/web"},
		{judgesAll("its plan usage 90% is at or over 80%"), "DEV-1", "box", "plan usage"},
		{judgesAll(""), "DEV-1", "ghost", "not a worker machine"},
		{judgesAll("every builder on it is busy"), "DEV-1", scheduler.Conductor, "busy"},
		{chooses("box"), "DEV-1", "box", ""},
	} {
		p := fleetPlacement{next: tt.next, placer: placer, repoOf: repoOf}
		why, err := p.MayTake(ctx, tracker.Ticket{Key: tt.key}, scheduler.Room{}, tt.machine)
		if err != nil || (tt.want == "") != (why == "") || !strings.Contains(why, tt.want) {
			t.Errorf("%s on %s: why = %q, %v; want %q", tt.key, tt.machine, why, err, tt.want)
		}
	}
}
