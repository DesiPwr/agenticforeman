package workers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var _ api.WorkerFleet = (*Service)(nil)

// History entries the fleet keeps. A pause or drain's detail
// starts with the state it left ("was online"), which Resume goes back to.
const (
	historyPaused   = "paused"
	historyDraining = "draining"
	historyDrained  = "drained"
	historyResumed  = "resumed"
	wasPrefix       = "was "
)

// figureWindow is how far back a panel's charts go.
const figureWindow = 24 * time.Hour

// boardStates are the states of a machine that joined: Setup lists these
// as rows, removed ones included, and leaves out those that only asked or
// were declined, which Needs you and the history keep.
var boardStates = []string{store.MachineApproved, store.MachineOnline, store.MachineOffline, store.MachinePaused,
	store.MachineDraining, store.MachineRemoved}

// WorkerBoard is every machine that joined, as Setup's rows, by name. A
// draining machine whose work finished is paused first.
func (s *Service) WorkerBoard(ctx context.Context) ([]api.WorkerRow, error) {
	if err := s.SettleDrains(ctx); err != nil {
		return nil, err
	}
	ms, err := s.cfg.Store.ListMachines(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := []api.WorkerRow{}
	for _, m := range ms {
		if !slices.Contains(boardStates, m.State) {
			continue
		}
		r, err := s.row(ctx, m)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// WorkerPanel is one machine's panel: its row, its last day's figures and
// its timings.
func (s *Service) WorkerPanel(ctx context.Context, name string) (api.WorkerPanel, error) {
	if err := s.SettleDrains(ctx); err != nil {
		return api.WorkerPanel{}, err
	}
	m, err := s.machine(ctx, name)
	if err != nil {
		return api.WorkerPanel{}, err
	}
	r, err := s.row(ctx, m)
	if err != nil {
		return api.WorkerPanel{}, err
	}
	fs, err := s.cfg.Store.ListMachineFigures(ctx, m.ID, s.now().Add(-figureWindow))
	if err != nil {
		return api.WorkerPanel{}, err //nolint:wrapcheck // the store says what it was doing
	}
	figures := make([]api.WorkerFigure, 0, len(fs))
	for _, f := range fs {
		figures = append(figures, api.WorkerFigure{At: f.At, SlotsBusy: f.SlotsBusy, Load: f.Load, MemoryFreeMB: f.MemoryFreeMB,
			DiskFreeMB: f.DiskFreeMB, Usage: f.Usage, RoundTripMS: f.RoundTripMS})
	}
	t, err := s.WorkerTimings(ctx, name)
	if err != nil {
		return api.WorkerPanel{}, err
	}
	return api.WorkerPanel{Row: r, Figures: figures, Timings: t}, nil
}

// PauseWorker pauses a working machine at once: it takes no work, and the
// tickets it holds are taken back for the conductor to give out again.
func (s *Service) PauseWorker(ctx context.Context, name string, h api.WorkerHold) (api.WorkerRow, error) {
	return s.hold(ctx, name, h, store.MachinePaused, historyPaused)
}

// DrainWorker lets a working machine finish what it holds and take nothing
// new; once its work is done it is paused, at once when it holds none.
func (s *Service) DrainWorker(ctx context.Context, name string, h api.WorkerHold) (api.WorkerRow, error) {
	return s.hold(ctx, name, h, store.MachineDraining, historyDraining)
}

func (s *Service) hold(ctx context.Context, name string, h api.WorkerHold, state, what string) (api.WorkerRow, error) {
	s.mu.Lock()
	m, err := s.machine(ctx, name)
	if err == nil {
		err = s.holdLocked(ctx, m, h, state, what)
	}
	s.mu.Unlock()
	if err != nil {
		return api.WorkerRow{}, err
	}
	if err := s.SettleDrains(ctx); err != nil {
		return api.WorkerRow{}, err
	}
	return s.rowNamed(ctx, name)
}

func (s *Service) holdLocked(ctx context.Context, m store.Machine, h api.WorkerHold, state, what string) error {
	if m.State == store.MachinePaused || m.State == store.MachineDraining || !slices.Contains(working, m.State) {
		return fmt.Errorf("machine %s is %s; only a working machine can be %s: %w", m.Name, m.State, state, api.ErrConflict)
	}
	was := m.State
	m.State = state
	if err := s.cfg.Store.UpdateMachine(ctx, m); err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	detail := wasPrefix + was
	if state == store.MachinePaused {
		back, err := s.takeBackWhy(ctx, m, "machine "+m.Name+" was paused")
		if err != nil {
			return err
		}
		if len(back) > 0 {
			detail += "; tickets taken back: " + list(back)
		}
	}
	if h.Why != "" {
		detail += "; " + h.Why
	}
	return s.record(ctx, m.ID, h.By, what, detail)
}

// ResumeWorker puts a paused or draining machine back in the state it was
// in before, so it takes work again.
func (s *Service) ResumeWorker(ctx context.Context, name string, h api.WorkerHold) (api.WorkerRow, error) {
	s.mu.Lock()
	err := s.resumeLocked(ctx, name, h)
	s.mu.Unlock()
	if err != nil {
		return api.WorkerRow{}, err
	}
	return s.rowNamed(ctx, name)
}

func (s *Service) resumeLocked(ctx context.Context, name string, h api.WorkerHold) error {
	m, err := s.machine(ctx, name)
	if err != nil {
		return err
	}
	if m.State != store.MachinePaused && m.State != store.MachineDraining {
		return fmt.Errorf("machine %s is %s; only a paused or draining machine can be resumed: %w", name, m.State, api.ErrConflict)
	}
	hist, err := s.cfg.Store.ListMachineHistory(ctx, m.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	m.State = stateBeforeHold(hist)
	if err := s.cfg.Store.UpdateMachine(ctx, m); err != nil {
		return err //nolint:wrapcheck // as above
	}
	return s.record(ctx, m.ID, h.By, historyResumed, "to "+m.State+prefixed("; ", h.Why))
}

func prefixed(p, s string) string {
	if s == "" {
		return ""
	}
	return p + s
}

// stateBeforeHold is the state the latest pause or drain left; approved
// when the history does not say.
func stateBeforeHold(hist []store.MachineHistory) string {
	for i := len(hist) - 1; i >= 0; i-- {
		e := hist[i]
		if e.What != historyPaused && e.What != historyDraining {
			continue
		}
		was, _, _ := strings.Cut(strings.TrimPrefix(e.Detail, wasPrefix), ";")
		if slices.Contains(working, was) && was != store.MachinePaused && was != store.MachineDraining {
			return was
		}
		break
	}
	return store.MachineApproved
}

// SettleDrains pauses each draining machine that holds no ticket any more:
// its running work finished. afm serve calls it on a timer, and every
// read of the board first.
func (s *Service) SettleDrains(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ms, err := s.cfg.Store.ListMachines(ctx)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	for _, m := range ms {
		if m.State != store.MachineDraining {
			continue
		}
		live, err := s.liveTickets(ctx, m)
		if err != nil {
			return err
		}
		if len(live) > 0 {
			continue
		}
		m.State = store.MachinePaused
		if err := s.cfg.Store.UpdateMachine(ctx, m); err != nil {
			return err //nolint:wrapcheck // as above
		}
		if err := s.record(ctx, m.ID, "afm", historyDrained, "its running work finished, so it is paused"); err != nil {
			return err
		}
	}
	return nil
}

// RemoveImpact says what removing a machine affects: the tickets it holds,
// which come back to the conductor.
func (s *Service) RemoveImpact(ctx context.Context, name string) (api.WorkerImpact, error) {
	m, err := s.machine(ctx, name)
	if err != nil {
		return api.WorkerImpact{}, err
	}
	live, err := s.liveTickets(ctx, m)
	if err != nil {
		return api.WorkerImpact{}, err
	}
	says := fmt.Sprintf("%s holds no ticket, so nothing comes back. Its key is refused from its next call.", name)
	if len(live) > 0 {
		var keys []string
		for _, t := range live {
			keys = append(keys, t.Ticket)
		}
		says = fmt.Sprintf("%s stops building %s; %s back to the conductor, which builds %s again from the last pushed commit. Its key is refused from its next call.",
			name, list(keys), plural(len(keys), "it comes", "they come"), plural(len(keys), "it", "them"))
	}
	return api.WorkerImpact{Name: name, Tickets: live, Says: says}, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func (s *Service) rowNamed(ctx context.Context, name string) (api.WorkerRow, error) {
	m, err := s.machine(ctx, name)
	if err != nil {
		return api.WorkerRow{}, err
	}
	return s.row(ctx, m)
}

func (s *Service) row(ctx context.Context, m store.Machine) (api.WorkerRow, error) {
	v, err := s.view(ctx, m)
	if err != nil {
		return api.WorkerRow{}, err
	}
	live, err := s.liveTickets(ctx, m)
	if err != nil {
		return api.WorkerRow{}, err
	}
	takes, why := s.work(m, len(live))
	return api.WorkerRow{WorkerMachine: v, Online: m.State == store.MachineOnline, SlotsBusy: len(live), Building: live,
		TakesWork: takes, Work: why}, nil
}

// liveTickets are the tickets m holds under a live lease, oldest first.
func (s *Service) liveTickets(ctx context.Context, m store.Machine) ([]api.WorkerTicket, error) {
	leases, err := s.cfg.Store.ListMachineLeases(ctx, m.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := []api.WorkerTicket{}
	for _, l := range leases {
		if l.RevokedAt.IsZero() {
			out = append(out, api.WorkerTicket{Ticket: l.Ticket, Run: l.RunID, Since: l.GrantedAt})
		}
	}
	return out, nil
}

// work says whether m gets work now and why, or why not, busy slots in use.
func (s *Service) work(m store.Machine, busy int) (bool, string) {
	switch m.State {
	case store.MachineRemoved:
		return false, "removed: it takes no work, and its key is refused"
	case store.MachinePaused:
		return false, "paused: it takes no work until you resume it"
	case store.MachineDraining:
		return false, fmt.Sprintf("draining: it finishes the %s it holds, then pauses; it takes no new work", plural(busy, "ticket", fmt.Sprintf("%d tickets", busy)))
	case store.MachineOffline:
		return false, "offline: it has not checked in since " + seen(m.LastSeen) + ", so its work comes back here"
	case store.MachineApproved:
		return false, "not connected yet: it takes work once it checks in"
	}
	switch {
	case len(m.Servers) == 0:
		return false, "it serves no server, so it takes no work: turn a server on"
	case !m.Serves(s.cfg.Server):
		return false, fmt.Sprintf("it serves %s, not this server (%s)", list(m.Servers), s.cfg.Server)
	case len(m.ReposAllowed) == 0:
		return false, "it may build no repo, so it takes no work: choose a repo"
	case m.SlotsAllowed <= 0:
		return false, "it is allowed no slot, so it takes no work: raise its slots"
	case busy >= m.SlotsAllowed:
		return false, fmt.Sprintf("every slot is busy (%d of %d): it takes more as tickets finish", busy, m.SlotsAllowed)
	}
	return true, fmt.Sprintf("takes work: %d of %d slots free, for %s", m.SlotsAllowed-busy, m.SlotsAllowed, list(m.ReposAllowed))
}

func seen(t time.Time) string {
	if t.IsZero() {
		return "it joined"
	}
	return t.UTC().Format(time.RFC3339)
}

// takeBackWhy revokes every live lease m holds, saying why, and says which
// tickets came back. Through the reclaimer when there is one, so the
// build waiting on each lease ends and its ticket is placed again.
func (s *Service) takeBackWhy(ctx context.Context, m store.Machine, why string) ([]string, error) {
	leases, err := s.cfg.Store.ListMachineLeases(ctx, m.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	revoke := s.cfg.Store.RevokeMachineLease
	if s.cfg.Reclaim != nil {
		revoke = s.cfg.Reclaim.Revoke
	}
	var back []string
	for _, l := range leases {
		if !l.RevokedAt.IsZero() {
			continue
		}
		if err := revoke(ctx, l.ID, why); err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err //nolint:wrapcheck // as above
		}
		back = append(back, l.Ticket)
	}
	return back, nil
}
