package fleet

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// DefaultFailures is how many tickets must fail on a machine and pass
// elsewhere before it is paused: one could be the ticket's own flake.
const DefaultFailures = 2

// What a machine's history says of its health.
const (
	HistoryBuildFailed     = "build failed"
	HistoryPassedElsewhere = "failed here, passed elsewhere"
	HistoryHealthPause     = "paused: builds fail here"
	HistorySelfTest        = "self-test"
	HistoryCause           = "self-test found"
	HistoryResumed         = "resumed"
)

// The checks of a self-test, by name.
const (
	CheckDocker = "docker"
	CheckStack  = "stack"
	CheckDisk   = "disk"
	CheckMemory = "memory"
)

// BuildFailed keeps that ticket's build failed on machine.
func (w *Watcher) BuildFailed(ctx context.Context, machine, ticket string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	m, err := w.cfg.Store.MachineByName(ctx, machine)
	if err != nil {
		return fmt.Errorf("record a failed build on %s: %w", machine, err)
	}
	return w.note(ctx, m, HistoryBuildFailed, ticket)
}

// BuildPassed keeps that ticket's build passed on where (a machine's name,
// or the conductor), and pauses each other machine it failed on that now
// has DefaultFailures such tickets since it last resumed.
func (w *Watcher) BuildPassed(ctx context.Context, where, ticket string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	ms, err := w.cfg.Store.ListMachines(ctx)
	if err != nil {
		return fmt.Errorf("read the worker machines: %w", err)
	}
	for _, m := range ms {
		if m.Name == where {
			continue
		}
		if err := w.passedElsewhere(ctx, m, where, ticket); err != nil {
			return err
		}
	}
	return nil
}

// passedElsewhere notes on m that ticket, which failed on it, passed on
// where, and pauses m when enough have.
func (w *Watcher) passedElsewhere(ctx context.Context, m store.Machine, where, ticket string) error {
	hist, err := w.cfg.Store.ListMachineHistory(ctx, m.ID)
	if err != nil {
		return fmt.Errorf("read machine %s's history: %w", m.Name, err)
	}
	fresh := hist[lastIndex(hist, HistoryResumed)+1:]
	if !has(fresh, HistoryBuildFailed, ticket) || hasTicket(fresh, HistoryPassedElsewhere, ticket) {
		return nil
	}
	if err := w.note(ctx, m, HistoryPassedElsewhere, ticket+" passed on "+where); err != nil {
		return err
	}
	tickets := append(since(fresh, HistoryPassedElsewhere), ticket)
	if len(tickets) < w.cfg.Failures {
		return nil
	}
	return w.pause(ctx, m, fmt.Sprintf("builds of %s failed here and passed elsewhere", strings.Join(tickets, ", ")))
}

// has is whether an entry among hist says what with exactly detail.
func has(hist []store.MachineHistory, what, detail string) bool {
	for _, h := range hist {
		if h.What == what && h.Detail == detail {
			return true
		}
	}
	return false
}

// hasTicket is whether an entry among hist says what of ticket.
func hasTicket(hist []store.MachineHistory, what, ticket string) bool {
	for _, h := range hist {
		if h.What == what && takenTicket(h.Detail) == ticket {
			return true
		}
	}
	return false
}

// pause pauses m for its health and takes its work back.
func (w *Watcher) pause(ctx context.Context, m store.Machine, why string) error {
	ok, err := w.cfg.Store.SwapMachineState(ctx, m.ID, []string{store.MachineOnline, store.MachineDraining}, store.MachinePaused)
	if err != nil {
		return fmt.Errorf("pause machine %s: %w", m.Name, err)
	}
	if !ok {
		return nil
	}
	w.cfg.Log.Warn("a worker is paused until a self-test on it passes", "machine", m.Name, "why", why)
	if err := w.note(ctx, m, HistoryHealthPause, why); err != nil {
		return err
	}
	return w.takeBack(ctx, m, m.Name+" is paused: "+why)
}

// healthPaused is whether m's latest pause is one for its health, and the
// cause its self-test found, if any yet.
func healthPaused(m store.Machine, hist []store.MachineHistory) (bool, string) {
	if m.State != store.MachinePaused {
		return false, ""
	}
	i := lastIndex(hist, HistoryHealthPause, HistoryResumed)
	if i < 0 || hist[i].What != HistoryHealthPause {
		return false, ""
	}
	if c := lastIndex(hist[i:], HistoryCause); c >= 0 {
		return true, hist[i+c].Detail
	}
	return true, ""
}

// answerPaused says in a check-in's answer why m is paused, and asks a
// machine paused for its health to test itself.
func (w *Watcher) answerPaused(ctx context.Context, m store.Machine, ans *workerproto.CheckInAnswer) error {
	hist, err := w.cfg.Store.ListMachineHistory(ctx, m.ID)
	if err != nil {
		return fmt.Errorf("read machine %s's history: %w", m.Name, err)
	}
	health, cause := healthPaused(m, hist)
	switch {
	case health && cause != "":
		ans.Paused, ans.SelfTest = cause, true
	case health:
		ans.Paused, ans.SelfTest = "builds fail on this machine that pass elsewhere; it tests itself to find why", true
	default:
		ans.Paused = "this machine is paused"
	}
	return nil
}

// SelfTest keeps a paused machine's self-test: one that passes resumes it;
// one that fails names the cause, recorded and told once while it stays
// the same. A machine not paused for its health only has it recorded.
func (w *Watcher) SelfTest(ctx context.Context, st workerproto.SelfTest) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	m, err := w.machine(ctx, st.Machine)
	if err != nil {
		return err
	}
	hist, err := w.cfg.Store.ListMachineHistory(ctx, m.ID)
	if err != nil {
		return fmt.Errorf("read machine %s's history: %w", m.Name, err)
	}
	health, cause := healthPaused(m, hist)
	if !health {
		return nil
	}
	if st.Passed() {
		return w.resume(ctx, m)
	}
	found := failures(st.Checks)
	if found == cause {
		return nil
	}
	w.cfg.Log.Warn("a paused worker's self-test found the cause", "machine", m.Name, "cause", found)
	return w.note(ctx, m, HistoryCause, found)
}

// resume puts a machine paused for its health back online.
func (w *Watcher) resume(ctx context.Context, m store.Machine) error {
	ok, err := w.cfg.Store.SwapMachineState(ctx, m.ID, []string{store.MachinePaused}, store.MachineOnline)
	if err != nil {
		return fmt.Errorf("resume machine %s: %w", m.Name, err)
	}
	if !ok {
		return nil
	}
	w.cfg.Log.Info("a paused worker passed its self-test and takes work again", "machine", m.Name)
	return w.note(ctx, m, HistoryResumed, "its self-test passed")
}

// failures names each failed check and what it found.
func failures(checks []workerproto.Check) string {
	var out []string
	for _, c := range checks {
		if !c.OK {
			out = append(out, checkLabel(c.Name)+": "+c.Detail)
		}
	}
	if len(out) == 0 {
		return "the self-test ran no checks"
	}
	return strings.Join(out, "; ")
}

// checkLabel is a check's name as the operator reads it.
func checkLabel(name string) string {
	switch name {
	case CheckDocker:
		return "Docker does not answer"
	case CheckStack:
		return "a stack does not start"
	case CheckDisk:
		return "disk is short"
	case CheckMemory:
		return "memory is short"
	}
	return name + " failed"
}

// pausedNotice is m's notice while paused for its health, once its
// self-test found the cause.
func pausedNotice(m store.Machine, hist []store.MachineHistory) (Notice, bool) {
	health, cause := healthPaused(m, hist)
	if !health || cause == "" {
		return Notice{}, false
	}
	p := lastIndex(hist, HistoryHealthPause)
	return Notice{Kind: NoticePaused, Machine: m.Name, Since: hist[p].At, LastSeen: m.LastSeen,
		Why: hist[p].Detail + "; its self-test found: " + cause, Tickets: since(hist[p+1:], HistoryTookBack)}, true
}
