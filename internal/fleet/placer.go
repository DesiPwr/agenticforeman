package fleet

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// PlacerStore is what the placer reads. *store.Store is one.
type PlacerStore interface {
	ListMachines(ctx context.Context) ([]store.Machine, error)
	LiveMachineLeases(ctx context.Context, machine int64) ([]store.MachineLease, error)
}

// MinFreeCores is the least a worker must have free to take a ticket: one
// core for its builder and stack.
const MinFreeCores = 1.0

// Room is what a worker has free now, as it measured and reported it
// : the cores it leaves idle and Docker's free memory in bytes,
// capacity.Unknown when it reported no Docker.
type Room struct {
	Cores      float64
	DockerFree int64
}

// Placer chooses a worker for a ticket: an online one serving this
// server, allowed the ticket's repo, with a free slot and, when Room reads
// one, room for the ticket's stack (Docker memory for StackNeed of its
// repo and the margin, and a core free); of those, the one with the most
// cores free, then Docker memory, then free slots. None ("") leaves the
// ticket on the conductor. A worker whose room was never read is judged by
// its slots alone.
type Placer struct {
	Store     PlacerStore
	Server    string
	Room      func(ctx context.Context, m store.Machine) (Room, bool)
	StackNeed func(ctx context.Context, repo string) int64
}

// fit is one worker that may take a ticket, with its room.
type fit struct {
	name  string
	free  int
	room  Room
	known bool
}

// PlaceIn is the worker a ticket in repo builds on and why, "" when no
// worker may take it now.
func (p Placer) PlaceIn(ctx context.Context, repo string) (string, string) {
	ms, err := p.Store.ListMachines(ctx)
	if err != nil {
		return "", "could not read the worker machines: " + err.Error()
	}
	var fits []fit
	var held []string
	for _, m := range ms {
		f, why := p.fits(ctx, m, repo)
		switch {
		case why != "":
			held = append(held, why)
		case f.free > 0:
			fits = append(fits, f)
		}
	}
	if len(fits) == 0 {
		if len(held) > 0 {
			return "", "no online worker has room for " + repo + ": " + strings.Join(held, "; ")
		}
		return "", "no online worker has a free slot for " + repo
	}
	best := slices.MaxFunc(fits, func(a, b fit) int {
		return cmp.Or(cmp.Compare(a.room.Cores, b.room.Cores), cmp.Compare(a.room.DockerFree, b.room.DockerFree),
			cmp.Compare(a.free, b.free), strings.Compare(b.name, a.name))
	})
	if best.known {
		return best.name, fmt.Sprintf("%s is online with %.1f cores and %s of Docker's memory free, and %d free slots, for %s",
			best.name, best.room.Cores, dockerText(best.room.DockerFree), best.free, repo)
	}
	return best.name, fmt.Sprintf("%s is online with %d free slots for %s", best.name, best.free, repo)
}

// fits is m's free slots and room for a ticket in repo, or why its room
// does not fit; a machine that may not take the repo at all has no slot.
func (p Placer) fits(ctx context.Context, m store.Machine, repo string) (fit, string) {
	if !p.takes(m, repo) {
		return fit{}, ""
	}
	ls, err := p.Store.LiveMachineLeases(ctx, m.ID)
	if err != nil {
		return fit{}, ""
	}
	f := fit{name: m.Name, free: m.SlotsAllowed - len(ls), room: Room{DockerFree: capacity.Unknown}}
	if f.free <= 0 || p.Room == nil {
		return f, ""
	}
	if f.room, f.known = p.Room(ctx, m); !f.known {
		f.room = Room{DockerFree: capacity.Unknown}
		return f, ""
	}
	return f, p.roomWhy(ctx, m.Name, f.room, repo)
}

// roomWhy says why room does not fit a ticket in repo, "" when it does.
func (p Placer) roomWhy(ctx context.Context, name string, room Room, repo string) string {
	if room.Cores < MinFreeCores {
		return fmt.Sprintf("%s has %.1f cores free, under the %.0f a ticket needs", name, room.Cores, MinFreeCores)
	}
	if room.DockerFree == capacity.Unknown || p.StackNeed == nil {
		return ""
	}
	need := p.StackNeed(ctx, repo)
	if need > 0 && room.DockerFree-need < capacity.DefaultDockerMargin {
		return fmt.Sprintf("%s has %s of Docker's memory free, and %s's stack needs %s with %s to spare",
			name, dockerText(room.DockerFree), repo, resources.FormatBytes(need), resources.FormatBytes(capacity.DefaultDockerMargin))
	}
	return ""
}

func dockerText(n int64) string {
	if n == capacity.Unknown {
		return "an unknown amount"
	}
	return resources.FormatBytes(n)
}

// Allows says whether the worker named machine may take a ticket in repo
// now, and why not: online, serving this server, allowed the repo, with a
// slot its live leases leave free, and room for the ticket's stack.
func (p Placer) Allows(ctx context.Context, machine, repo string) (bool, string) {
	ms, err := p.Store.ListMachines(ctx)
	if err != nil {
		return false, "could not read the worker machines: " + err.Error()
	}
	i := slices.IndexFunc(ms, func(m store.Machine) bool { return m.Name == machine })
	if i < 0 {
		return false, machine + " is not a worker machine here"
	}
	m := ms[i]
	if !p.takes(m, repo) {
		return false, fmt.Sprintf("%s may not take a ticket in %s now", m.Name, repo)
	}
	ls, err := p.Store.LiveMachineLeases(ctx, m.ID)
	if err != nil {
		return false, fmt.Sprintf("could not read %s's leases: %s", m.Name, err)
	}
	if len(ls) >= m.SlotsAllowed {
		return false, fmt.Sprintf("every one of %s's %d slots holds a ticket", m.Name, m.SlotsAllowed)
	}
	if p.Room == nil {
		return true, ""
	}
	if room, ok := p.Room(ctx, m); ok {
		if why := p.roomWhy(ctx, m.Name, room, repo); why != "" {
			return false, why
		}
	}
	return true, ""
}

// takes says whether m may build a ticket in repo, slots aside.
func (p Placer) takes(m store.Machine, repo string) bool {
	if m.State != store.MachineOnline || m.SlotsAllowed <= 0 || repo == "" {
		return false
	}
	if p.Server != "" && !m.Serves(p.Server) {
		return false
	}
	return slices.ContainsFunc(m.ReposAllowed, func(r string) bool { return strings.EqualFold(r, repo) })
}
