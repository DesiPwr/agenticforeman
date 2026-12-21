package link

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Versions are the afm release and pack version a machine runs. A pack's
// version is its commit, never a hash of its files: a rendered pack holds
// its owner's own keys, so two machines on one pack differ in content.
type Versions struct {
	AFM  string `json:"afm"`
	Pack string `json:"pack"`
}

// Gate says whether a machine on ours may take the conductor's work, and
// when not, what its owner reads: which version to move to.
func Gate(conductor, ours Versions) (bool, string) {
	switch {
	case ours.AFM != conductor.AFM:
		return false, fmt.Sprintf("this machine runs afm %s and the conductor afm %s: it takes no work until it finishes what it holds, updates itself to %s and rejoins",
			orNone(ours.AFM), orNone(conductor.AFM), orNone(conductor.AFM))
	case ours.Pack != conductor.Pack:
		return false, fmt.Sprintf("this machine has pack %s and the conductor pack %s: it takes no work until its owner fetches and renders pack %s with their own access and keys",
			orNone(ours.Pack), orNone(conductor.Pack), orNone(conductor.Pack))
	}
	return true, "this machine runs the conductor's afm and pack"
}

func orNone(v string) string {
	if v == "" {
		return "(none)"
	}
	return v
}

// PackVersion is the version of the pack in dir: its git commit, "" when
// dir is not in a git repository (a pack with no version, which only
// another with none matches).
func PackVersion(ctx context.Context, dir string) string {
	if dir == "" {
		return ""
	}
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "HEAD").Output() //nolint:gosec // G204: the operator's own pack folder
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// machineFinder reads a machine by name.
type machineFinder interface {
	MachineByName(ctx context.Context, name string) (store.Machine, error)
}

// OnVersions is a placement that sends a ticket to a worker only while
// the worker runs the conductor's afm and pack; otherwise the conductor
// builds it, and the ticket's record says why.
type OnVersions struct {
	Next     scheduler.Placement
	Machines machineFinder
	Versions func() Versions
}

// Place asks Next, keeping its choice only for a worker on our versions.
func (o OnVersions) Place(ctx context.Context, t tracker.Ticket) (scheduler.Place, error) {
	p, err := o.Next.Place(ctx, t)
	return o.keep(ctx, p, err)
}

// PlaceIn is Place weighing the run's room, when Next weighs one: without
// it a busy conductor looked free and kept every ticket.
func (o OnVersions) PlaceIn(ctx context.Context, t tracker.Ticket, room scheduler.Room) (scheduler.Place, error) {
	rp, ok := o.Next.(scheduler.RoomPlacement)
	if !ok {
		return o.Place(ctx, t)
	}
	p, err := rp.PlaceIn(ctx, t, room)
	return o.keep(ctx, p, err)
}

// MayTake says why machine may not take t now, a ticket pinned to it
// : a worker not on our versions, by the same gate that keeps a
// placement, else whatever Next says; "" when it may.
func (o OnVersions) MayTake(ctx context.Context, t tracker.Ticket, room scheduler.Room, machine string) (string, error) {
	if machine != scheduler.Conductor {
		m, err := o.Machines.MachineByName(ctx, machine)
		if err != nil {
			return "", fmt.Errorf("check machine %s's versions: %w", machine, err)
		}
		if ok, why := Gate(o.Versions(), Versions{AFM: m.AFMVersion, Pack: m.PackVersion}); !ok {
			return why, nil
		}
	}
	pp, ok := o.Next.(scheduler.PinnedPlacement)
	if !ok {
		return "", nil
	}
	return pp.MayTake(ctx, t, room, machine) //nolint:wrapcheck // the placement's own answer
}

// keep keeps Next's choice p only for a worker on our versions.
func (o OnVersions) keep(ctx context.Context, p scheduler.Place, err error) (scheduler.Place, error) {
	if err != nil || p.Machine == scheduler.Conductor {
		return p, err //nolint:wrapcheck // the placement's own answer
	}
	m, err := o.Machines.MachineByName(ctx, p.Machine)
	if err != nil {
		return scheduler.Place{}, fmt.Errorf("check machine %s's versions: %w", p.Machine, err)
	}
	if ok, why := Gate(o.Versions(), Versions{AFM: m.AFMVersion, Pack: m.PackVersion}); !ok {
		return scheduler.Place{Machine: scheduler.Conductor, Why: fmt.Sprintf("the conductor builds it, not %s: %s", m.Name, why)}, nil
	}
	return p, nil
}
