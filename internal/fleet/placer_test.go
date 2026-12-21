package fleet

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeMachines are workers with their live leases.
type fakeMachines struct {
	ms     []store.Machine
	leases map[int64]int
}

func (f fakeMachines) ListMachines(context.Context) ([]store.Machine, error) { return f.ms, nil }

func (f fakeMachines) LiveMachineLeases(_ context.Context, id int64) ([]store.MachineLease, error) {
	return make([]store.MachineLease, f.leases[id]), nil
}

func worker(id int64, name string, slots int) store.Machine {
	return store.Machine{ID: id, Name: name, State: store.MachineOnline, SlotsAllowed: slots, ReposAllowed: []string{"o/api"}}
}

// roomPlacer places over ann, with four free slots but little room, and
// bob, with one free slot and plenty.
func roomPlacer(rooms map[string]Room) Placer {
	return Placer{
		Store: fakeMachines{ms: []store.Machine{worker(1, "ann", 4), worker(2, "bob", 1)}},
		Room: func(_ context.Context, m store.Machine) (Room, bool) {
			r, ok := rooms[m.Name]
			return r, ok
		},
		StackNeed: func(context.Context, string) int64 { return 3 << 30 },
	}
}

// The placer chooses a worker by its room, the cores it has free and the
// Docker memory free for the ticket's stack, not by its free slots alone.
func TestThePlacerChoosesAWorkerByRoom(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := roomPlacer(map[string]Room{"ann": {Cores: 1.5, DockerFree: 8 << 30}, "bob": {Cores: 6, DockerFree: 8 << 30}})
	if m, why := p.PlaceIn(ctx, "o/api"); m != "bob" || !strings.Contains(why, "cores") {
		t.Errorf("chose %q (%s); want bob, with the most cores free, over ann's free slots", m, why)
	}
	p = roomPlacer(map[string]Room{"ann": {Cores: 4, DockerFree: 8 << 30}, "bob": {Cores: 8, DockerFree: 2 << 30}})
	if m, _ := p.PlaceIn(ctx, "o/api"); m != "ann" {
		t.Errorf("chose %q; want ann, as bob's Docker has no room for the 3 GiB stack", m)
	}
	p = roomPlacer(map[string]Room{"ann": {Cores: 0.5, DockerFree: 8 << 30}, "bob": {Cores: 8, DockerFree: 1 << 30}})
	if m, why := p.PlaceIn(ctx, "o/api"); m != "" || !strings.Contains(why, "room") {
		t.Errorf("chose %q (%s); want none, as neither has room", m, why)
	}
}

// Allows refuses a worker whose room does not fit the ticket's stack or
// leaves no core free, even with a free slot, and saying why.
func TestThePlacerAllowsAWorkerOnlyWithRoom(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := roomPlacer(map[string]Room{"ann": {Cores: 0.5, DockerFree: 8 << 30}, "bob": {Cores: 6, DockerFree: 2 << 30}})
	if ok, why := p.Allows(ctx, "ann", "o/api"); ok || !strings.Contains(why, "cores") {
		t.Errorf("ann: %v %q; want refused for its cores", ok, why)
	}
	if ok, why := p.Allows(ctx, "bob", "o/api"); ok || !strings.Contains(why, "Docker") {
		t.Errorf("bob: %v %q; want refused for its Docker memory", ok, why)
	}
	p = roomPlacer(map[string]Room{"bob": {Cores: 6, DockerFree: 8 << 30}})
	if ok, why := p.Allows(ctx, "bob", "o/api"); !ok {
		t.Errorf("bob with room: refused, %q", why)
	}
	if ok, _ := p.Allows(ctx, "ann", "o/api"); !ok {
		t.Error("ann, whose room was never reported, refused: a worker not yet measured is judged by its slots")
	}
}

// The placement chooses the online worker with the most free slots that
// serves the repo, and the conductor when none has a slot.
func TestThePlacementChoosesAWorkerWithAFreeSlot(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := context.Background()
	ann := r.ann
	ann.SlotsAllowed, ann.ReposAllowed, ann.Servers = 1, []string{"o/api"}, []string{"main"}
	if err := r.st.UpdateMachine(ctx, ann); err != nil {
		t.Fatal(err)
	}
	p := Placer{Store: r.st, Server: "main"}
	if m, _ := p.PlaceIn(ctx, "o/api"); m != "" {
		t.Errorf("before ann-mbp checks in chose %q; want none", m)
	}
	r.checkIn()
	if m, _ := p.PlaceIn(ctx, "o/web"); m != "" {
		t.Errorf("for o/web chose %q; want none, as ann-mbp does not serve it", m)
	}
	if m, why := p.PlaceIn(ctx, "o/api"); m != "ann-mbp" || why == "" {
		t.Errorf("chose %q (%s); want ann-mbp", m, why)
	}
	if _, err := r.st.GrantMachineLease(ctx, store.MachineLease{RunID: r.run, Ticket: "DEV-1", MachineID: ann.ID}); err != nil {
		t.Fatal(err)
	}
	if m, _ := p.PlaceIn(ctx, "o/api"); m != "" {
		t.Errorf("with ann-mbp's one slot taken chose %q; want none", m)
	}
}

// Allows checks one machine a placement chose against the same rules.
func TestThePlacerAllowsAMachineOnlyWithAFreeSlotForTheRepo(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := context.Background()
	ann := r.ann
	ann.SlotsAllowed, ann.ReposAllowed, ann.Servers = 1, []string{"o/api"}, []string{"main"}
	if err := r.st.UpdateMachine(ctx, ann); err != nil {
		t.Fatal(err)
	}
	p := Placer{Store: r.st, Server: "main"}
	r.checkIn()
	for _, c := range []struct {
		machine, repo string
		ok            bool
	}{
		{"ann-mbp", "o/api", true},
		{"ann-mbp", "o/web", false},
		{"bob-mini", "o/api", false},
	} {
		if ok, why := p.Allows(ctx, c.machine, c.repo); ok != c.ok || (!ok && why == "") {
			t.Errorf("Allows(%s, %s) = %v %q; want %v", c.machine, c.repo, ok, why, c.ok)
		}
	}
	if _, err := r.st.GrantMachineLease(ctx, store.MachineLease{RunID: r.run, Ticket: "DEV-1", MachineID: ann.ID}); err != nil {
		t.Fatal(err)
	}
	if ok, why := p.Allows(ctx, "ann-mbp", "o/api"); ok || !strings.Contains(why, "slots") {
		t.Errorf("with its one slot taken Allows = %v %q; want refused", ok, why)
	}
}
