package link

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fixedPlace places every ticket on one machine.
type fixedPlace string

func (f fixedPlace) Place(context.Context, tracker.Ticket) (scheduler.Place, error) {
	return scheduler.Place{Machine: string(f), Why: "it was chosen"}, nil
}

func ticket(key string) tracker.Ticket { return tracker.Ticket{Key: key} }

func TestGateLetsWorkOnlyToAMachineOnTheConductorsVersions(t *testing.T) {
	c := Versions{AFM: "v2", Pack: "p2"}
	tests := []struct {
		ours Versions
		ok   bool
		want string
	}{
		{Versions{AFM: "v2", Pack: "p2"}, true, "conductor's afm and pack"},
		{Versions{AFM: "v1", Pack: "p2"}, false, "updates itself to v2"},
		{Versions{AFM: "v2", Pack: "p1"}, false, "renders pack p2"},
		{Versions{AFM: "v2", Pack: ""}, false, "pack (none)"},
	}
	for _, tt := range tests {
		ok, why := Gate(c, tt.ours)
		if ok != tt.ok || !strings.Contains(why, tt.want) {
			t.Errorf("Gate(%+v) = %v, %q; want %v naming %q", tt.ours, ok, why, tt.ok, tt.want)
		}
	}
}

func TestOnVersionsKeepsAChoiceItAgreesWith(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	if _, err := st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", State: store.MachineOnline, AFMVersion: "v2", PackVersion: "p2"}); err != nil {
		t.Fatal(err)
	}
	v := func() Versions { return Versions{AFM: "v2", Pack: "p2"} }
	p, err := OnVersions{Next: fixedPlace("ann-mbp"), Machines: st, Versions: v}.Place(ctx, ticket("DEV-1"))
	if err != nil || p.Machine != "ann-mbp" {
		t.Fatalf("placed %+v, %v; want the worker kept", p, err)
	}
	p, err = OnVersions{Next: scheduler.ConductorOnly{}, Machines: st, Versions: v}.Place(ctx, ticket("DEV-2"))
	if err != nil || p.Machine != scheduler.Conductor {
		t.Fatalf("placed %+v, %v; want the conductor kept", p, err)
	}
	_, err = OnVersions{Next: fixedPlace("ghost"), Machines: st, Versions: v}.Place(ctx, ticket("DEV-1"))
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an unknown machine gave %v, want ErrNotFound", err)
	}
}

// roomPlace places every ticket on machine and keeps the room it weighed.
type roomPlace struct {
	machine string
	got     *scheduler.Room
}

func (r roomPlace) Place(context.Context, tracker.Ticket) (scheduler.Place, error) {
	return scheduler.Place{Machine: r.machine, Why: "it was chosen"}, nil
}

func (r roomPlace) PlaceIn(_ context.Context, _ tracker.Ticket, room scheduler.Room) (scheduler.Place, error) {
	*r.got = room
	return scheduler.Place{Machine: r.machine, Why: "it was chosen with the room"}, nil
}

// PlaceIn hands the run's room to a Next that weighs one and
// checks its choice as Place does; a Next that weighs none, or an empty
// room, places as Place always has.
func TestOnVersionsPassesTheRunsRoomOn(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	for _, m := range []store.Machine{
		{Name: "ann-mbp", State: store.MachineOnline, AFMVersion: "v2", PackVersion: "p2"},
		{Name: "old-box", State: store.MachineOnline, AFMVersion: "v1", PackVersion: "p2"},
	} {
		if _, err := st.CreateMachine(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	v := func() Versions { return Versions{AFM: "v2", Pack: "p2"} }
	room := scheduler.Room{ConductorBusy: 1, WorkerFree: map[string]int{"ann-mbp": 2}}
	var got scheduler.Room
	tests := []struct {
		name    string
		next    scheduler.Placement
		room    scheduler.Room
		machine string
		why     string
	}{
		{"a Next that weighs no room places as Place does", fixedPlace("ann-mbp"), room, "ann-mbp", "it was chosen"},
		{"a Next that weighs the room is given it", roomPlace{machine: "ann-mbp", got: &got}, room, "ann-mbp", "it was chosen with the room"},
		{"an empty room is passed on as it is", roomPlace{machine: "ann-mbp", got: &got}, scheduler.Room{}, "ann-mbp", "it was chosen with the room"},
		{"a worker on other versions is still refused", roomPlace{machine: "old-box", got: &got}, room, scheduler.Conductor, "not old-box"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got = scheduler.Room{ConductorFree: -1}
			o := OnVersions{Next: tt.next, Machines: st, Versions: v}
			p, err := o.PlaceIn(ctx, ticket("DEV-1"), tt.room)
			if err != nil || p.Machine != tt.machine || !strings.Contains(p.Why, tt.why) {
				t.Fatalf("PlaceIn = %+v, %v; want %s saying %q", p, err, tt.machine, tt.why)
			}
			if _, weighs := tt.next.(roomPlace); weighs {
				checkWeighed(t, got, tt.room)
				return
			}
			if want, err := o.Place(ctx, ticket("DEV-1")); err != nil || want != p {
				t.Errorf("PlaceIn = %+v; Place = %+v, %v; want them alike", p, want, err)
			}
		})
	}
}

// checkWeighed checks the room a Next weighed is the run's.
func checkWeighed(t *testing.T, got, want scheduler.Room) {
	t.Helper()
	if got.ConductorBusy != want.ConductorBusy || len(got.WorkerFree) != len(want.WorkerFree) {
		t.Errorf("Next weighed %+v; want the run's room %+v", got, want)
	}
}

func TestPackVersionIsThePacksCommit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if PackVersion(ctx, dir) != "" || PackVersion(ctx, "") != "" {
		t.Fatal("a pack outside git has a version")
	}
	repo := gitRepo(t, map[string]string{"pack.toml": "[tracker]\n"})
	head, err := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := PackVersion(ctx, repo); got != strings.TrimSpace(string(head)) {
		t.Fatalf("PackVersion = %q, want the commit %s", got, head)
	}
}
