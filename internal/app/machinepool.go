package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// defaultExpected is how long a ticket is expected to take when nothing
// better is known.
const defaultExpected = 45 * time.Minute

// machinePool is a run's machines as placement weighs them: the
// conductor, which the scheduler asks only once it has a builder free, and
// each online worker serving server. room reads the conductor's own
// figures, as its capacity checks do; nil reads none. connectors are
// those the review needs and those the conductor has. stack says the
// repo has a stack whose images a machine builds before its first ticket.
type machinePool struct {
	st         *store.Store
	repo       string
	server     string
	now        func() time.Time
	room       func(ctx context.Context) capacity.Room
	connectors reviewConnectors
	stack      bool
}

// runPlacement scores a run's machines for each ticket, the conductor
// weighed by its own capacity gate's reading and its review's servers.
func runPlacement(st *store.Store, o cli.RunOptions, p pack.Pack, deps scheduler.Deps) scheduler.Scored {
	gate, _ := deps.Capacity.(*capacity.Gate)
	home, _ := os.UserHomeDir()
	return scheduler.Scored{Machines: runMachinePool(st, withPackGate(o, p), gate, os.Getenv, home, deps.Log)}
}

// runMachinePool is the pool of a run with options o (its pack's review
// settings applied): the workers serving o's server; the conductor read
// by gate, nil for none; the
// servers o's review needs, found as Claude Code finds them with getenv
// and home; a stack when o has Compose files.
func runMachinePool(st *store.Store, o cli.RunOptions, gate *capacity.Gate, getenv func(string) string, home string,
	log *slog.Logger) machinePool {
	p := machinePool{st: st, repo: o.GitHubRepo, server: cmp.Or(o.Server, unnamedServer), stack: len(o.Compose) > 0}
	if gate != nil {
		p.room = gate.Room
	}
	if o.GateSkill == "" {
		return p
	}
	p.connectors.needs = pack.ToolServers(o.GateTools)
	s, err := packServers(getenv, home, o)
	if err != nil {
		// Without them the conductor is scored as having none, which the
		// run's own setup has already warned of.
		if log != nil {
			log.Warn("find the MCP servers the review needs, for placement", "err", err)
		}
		return p
	}
	p.connectors.has = slices.Sorted(maps.Keys(s.gate))
	return p
}

// reviewConnectors are the MCP servers a run's review needs (its pack's
// gate_tools name them) and those of them the operator added, which the
// conductor's agents get.
type reviewConnectors struct {
	needs []string
	has   []string
}

// Candidates are the conductor and the online workers. The conductor has
// its own room, the connectors the operator added and the repo cloned; a
// worker has its free slots, the usual checks on its latest figures, its
// hours, its link and the connectors its join checks found. Each has its
// past tickets of the repo, which say too whether a worker has the repo
// cloned and its images built.
func (p machinePool) Candidates(ctx context.Context, _ tracker.Ticket) (scheduler.Need, []scheduler.Candidate, error) {
	now := time.Now()
	if p.now != nil {
		now = p.now()
	}
	need := scheduler.Need{Repo: p.repo, Expected: defaultExpected, Connectors: p.connectors.needs}
	// Read at every placement, so a change holds from the next.
	limit, err := p.st.UsageLimit(ctx)
	if err != nil {
		return need, nil, err //nolint:wrapcheck // store errors say what failed
	}
	need.UsageLimit = limit
	placed, err := p.st.PlacedTickets(ctx, p.repo, scheduler.EventPlaced, pastStates...)
	if err != nil {
		return need, nil, err //nolint:wrapcheck // store errors say what failed
	}
	past := pastByMachine(placed)
	conductor, err := p.conductor(ctx, past[scheduler.Conductor])
	if err != nil {
		return need, nil, err
	}
	cands := []scheduler.Candidate{conductor}
	ms, err := p.st.ListMachines(ctx)
	if err != nil {
		return need, nil, err //nolint:wrapcheck // store errors say what failed
	}
	for _, m := range ms {
		if m.State != store.MachineOnline || !m.Serves(p.server) {
			continue
		}
		c, err := p.worker(ctx, m, past[m.Name], now)
		if err != nil {
			return need, nil, err
		}
		cands = append(cands, c)
	}
	return need, cands, nil
}

// worker is online worker m's candidate, with its past tickets h of the
// repo.
func (p machinePool) worker(ctx context.Context, m store.Machine, h machinePast, now time.Time) (scheduler.Candidate, error) {
	// One with no report yet is held by workerCandidate.
	latest, _, err := latestReport(ctx, p.st, m)
	if err != nil {
		return scheduler.Candidate{}, err
	}
	c := workerCandidate(m, latest, p.repo, now)
	if err := p.busyByLeases(ctx, m, latest, &c); err != nil {
		return scheduler.Candidate{}, err
	}
	if c.Connectors, err = joinConnectors(ctx, p.st, m); err != nil {
		return scheduler.Candidate{}, err
	}
	h.fill(&c)
	// A worker that built the repo before has it cloned; one that
	// finished a ticket of it has its stack's images built too.
	c.Warm, c.ImagesBuilt = h.done+h.failed > 0, h.done > 0 || (!p.stack && h.done+h.failed > 0)
	return c, nil
}

// busyByLeases counts m's live leases as busy when they outnumber its last
// report: a lease is granted as a ticket is handed over, before
// the worker reports it busy, so tickets placed between two reports
// spread over the workers rather than all going to the one that last
// reported idle.
func (p machinePool) busyByLeases(ctx context.Context, m store.Machine, latest *workerproto.Resources, c *scheduler.Candidate) error {
	ls, err := p.st.LiveMachineLeases(ctx, m.ID)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	reported := 0
	if latest != nil {
		reported = latest.SlotsBusy
	}
	c.Busy = max(reported, len(ls))
	if latest != nil {
		c.FreeSlots -= c.Busy - reported
	}
	return nil
}

// conductor is the conductor's candidate: one free slot, as the scheduler
// asks only with a builder free; its own room; the repo cloned, which it
// builds in; its images built when the repo has no stack or the conductor
// measured the stack's peak, which it does only by running it.
func (p machinePool) conductor(ctx context.Context, h machinePast) (scheduler.Candidate, error) {
	c := scheduler.Candidate{Machine: scheduler.Conductor, FreeSlots: 1, Warm: true, CPUIdle: capacity.Unknown,
		Connectors: p.connectors.has, ImagesBuilt: !p.stack}
	if p.room != nil {
		r := p.room(ctx)
		c.FreeMemoryMB, c.DockerRoomMB, c.CPUIdle, c.Usage = r.FreeMemoryMB, r.DockerRoomMB, r.CPUIdle, r.Usage
	}
	if p.stack {
		peak, err := p.st.StackPeak(ctx, p.repo)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return c, err //nolint:wrapcheck // store errors say what failed
		}
		c.ImagesBuilt = peak > 0
	}
	h.fill(&c)
	return c, nil
}

// joinConnectors are the connectors a worker's join checks found; none for
// a machine with no join request kept.
func joinConnectors(ctx context.Context, st *store.Store, m store.Machine) ([]string, error) {
	j, err := st.MachineJoinOf(ctx, m.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	var f struct {
		Connectors []string `json:"connectors"`
	}
	if err := json.Unmarshal([]byte(j.Facts), &f); err != nil {
		return nil, fmt.Errorf("read %s's join checks: %w", m.Name, err)
	}
	return f.Connectors, nil
}

// pastStates are the states a past ticket counts in: built (its pull
// request opened, merged or not) or failed (stalled).
var pastStates = []string{scheduler.StateReview, scheduler.StateDone, scheduler.StateStalled}

// machinePast is a machine's past tickets of a repo: how many it built and
// failed, and the minutes those with a known time took to a pull request.
type machinePast struct {
	done, failed int
	timed        int
	minutes      float64
}

func (h machinePast) avgMinutes() float64 {
	if h.timed == 0 {
		return 0
	}
	return h.minutes / float64(h.timed)
}

func (h machinePast) fill(c *scheduler.Candidate) {
	c.Done, c.Failed, c.AvgMinutes = h.done, h.failed, h.avgMinutes()
}

// pastByMachine counts each machine's past tickets by where each was last
// placed; a ticket never placed was built before placement was recorded,
// on the conductor.
func pastByMachine(placed []store.PlacedTicket) map[string]machinePast {
	out := map[string]machinePast{}
	for _, t := range placed {
		machine := scheduler.Conductor
		var p scheduler.Placed
		if t.Placed != "" && json.Unmarshal([]byte(t.Placed), &p) == nil && p.Machine != "" {
			machine = p.Machine
		}
		h := out[machine]
		if t.State == scheduler.StateStalled {
			h.failed++
		} else {
			h.done++
			if took := t.PROpenedAt.Sub(t.StartedAt); !t.PROpenedAt.IsZero() && !t.StartedAt.IsZero() && took > 0 {
				h.timed++
				h.minutes += took.Minutes()
			}
		}
		out[machine] = h
	}
	return out
}

func workerCandidate(m store.Machine, latest *workerproto.Resources, repo string, now time.Time) scheduler.Candidate {
	c := scheduler.Candidate{Machine: m.Name, CPUIdle: capacity.Unknown}
	row := workerRowOf(m, latest)
	c.Held = row.Held
	if latest != nil {
		c.FreeSlots = row.Slots - latest.SlotsBusy
		c.FreeMemoryMB, c.CPUIdle, c.Usage, c.RoundTripMS = latest.MemoryFreeMB, latest.CPUIdle, latest.Usage, latest.RoundTripMS
		c.DockerRoomMB = max(latest.DockerLimitMB-latest.DockerUsedMB, 0)
		if f := capacity.FiguresFrom(latest, disk.Limits{}); f.Weekly >= reportedLimits(latest).WeeklyCap {
			c.Held = fmt.Sprintf("its weekly plan usage is %.0f%%", f.Weekly*100)
		}
	}
	if len(m.ReposAllowed) > 0 && !slices.Contains(m.ReposAllowed, repo) {
		c.Held = fmt.Sprintf("it is not allowed %s", repo)
	}
	// Hours are read by the grammar approval checks them by, so approved
	// hours always read.
	end, inside, err := workerjoin.HoursEnd(m.HoursAllowed, now)
	switch {
	case err != nil:
		c.Held = fmt.Sprintf("its hours %q do not read: %v", m.HoursAllowed, err)
	case !inside:
		c.Held = fmt.Sprintf("it is outside its hours (%s)", m.HoursAllowed)
	default:
		c.HoursEnd = end
	}
	return c
}

// placedOf is where key was last placed to build and why, from the run's
// events; both empty before it was placed.
func placedOf(evs []store.Event, key string) (string, string) {
	for _, e := range slices.Backward(evs) {
		if e.Kind != scheduler.EventPlaced || e.Subject != key {
			continue
		}
		var p scheduler.Placed
		if json.Unmarshal([]byte(e.Body), &p) == nil {
			return p.Machine, p.Why
		}
	}
	return "", ""
}
