package link

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Link is one worker machine's link as the operator sees it: its
// addresses, the route it uses, over which network and why, the versions
// it runs beside the conductor's, and whether it may take work, saying
// what its owner must update when not.
type Link struct {
	Machine     string    `json:"machine"`
	State       string    `json:"state"`
	Addresses   []string  `json:"addresses"`
	Route       string    `json:"route"`
	Kind        Kind      `json:"kind"`
	Why         string    `json:"why"`
	LastSeen    time.Time `json:"last_seen"`
	AFMVersion  string    `json:"afm_version"`
	PackVersion string    `json:"pack_version"`
	Conductor   Versions  `json:"conductor"`
	Work        bool      `json:"work"`
	Needs       string    `json:"needs,omitempty"`
}

// linkReader reads what Links shows.
type linkReader interface {
	ListMachines(ctx context.Context) ([]store.Machine, error)
	ListMachineHistory(ctx context.Context, machine int64) ([]store.MachineHistory, error)
}

// Links are the links of every machine that was approved, removed ones
// left out, by name.
func Links(ctx context.Context, r linkReader, conductor Versions) ([]Link, error) {
	ms, err := r.ListMachines(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the machines: %w", err)
	}
	out := []Link{}
	for _, m := range ms {
		if m.State == store.MachineAsked || m.State == store.MachineDeclined || m.State == store.MachineRemoved {
			continue
		}
		l, err := linkOf(ctx, r, m, conductor)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

func linkOf(ctx context.Context, r linkReader, m store.Machine, conductor Versions) (Link, error) {
	hist, err := r.ListMachineHistory(ctx, m.ID)
	if err != nil {
		return Link{}, fmt.Errorf("read machine %s's history: %w", m.Name, err)
	}
	l := Link{
		Machine: m.Name, State: m.State, Addresses: m.Addresses, Route: m.Route, LastSeen: m.LastSeen,
		AFMVersion: m.AFMVersion, PackVersion: m.PackVersion, Conductor: conductor,
	}
	if l.Addresses == nil {
		l.Addresses = []string{}
	}
	if m.Route != "" {
		l.Kind = Classify(m.Route)
	}
	if h, ok := latest(hist, HistoryRoute); ok && routeOf(h.Detail) == m.Route {
		_, l.Why, _ = strings.Cut(h.Detail, "\n")
	}
	var why string
	l.Work, why = Gate(conductor, Versions{AFM: m.AFMVersion, Pack: m.PackVersion})
	if m.Route == "" {
		l.Work, why = false, "this machine has not connected over the link yet"
	}
	if !l.Work {
		l.Needs = why
	}
	return l, nil
}

// MachineLink is the link of the machine named name.
func MachineLink(ctx context.Context, r Machines, name string, conductor Versions) (Link, error) {
	m, err := r.MachineByName(ctx, name)
	if err != nil {
		return Link{}, fmt.Errorf("read machine %s: %w", name, err)
	}
	return linkOf(ctx, r, m, conductor)
}
