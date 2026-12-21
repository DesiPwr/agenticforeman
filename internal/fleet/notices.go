package fleet

import (
	"context"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The kinds of notice the operator gets about a machine, each its Needs
// you item's kind.
const (
	NoticeOffline = "machine_offline"
	NoticePaused  = "machine_paused"
)

// Notice is one thing about a machine the operator is told, once, while
// it lasts: the machine offline since when and why, with the tickets taken
// back from it; or paused, with the cause its self-test found.
type Notice struct {
	Kind     string    `json:"kind"`
	Machine  string    `json:"machine"`
	Since    time.Time `json:"since"`
	LastSeen time.Time `json:"last_seen"`
	Why      string    `json:"why"`
	Tickets  []string  `json:"tickets"`
}

// Notices are the notices about every machine now, by machine name: one
// for each machine offline, and one for each paused by its health once a
// self-test found the cause. A machine back online or resumed has none.
func (w *Watcher) Notices(ctx context.Context) ([]Notice, error) {
	ms, err := w.cfg.Store.ListMachines(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the worker machines: %w", err)
	}
	out := []Notice{}
	for _, m := range ms {
		if m.State != store.MachineOffline && m.State != store.MachinePaused {
			continue
		}
		hist, err := w.cfg.Store.ListMachineHistory(ctx, m.ID)
		if err != nil {
			return nil, fmt.Errorf("read machine %s's history: %w", m.Name, err)
		}
		if n, ok := notice(m, hist); ok {
			out = append(out, n)
		}
	}
	return out, nil
}

// notice is m's notice from its history, if it has one.
func notice(m store.Machine, hist []store.MachineHistory) (Notice, bool) {
	if m.State == store.MachinePaused {
		return pausedNotice(m, hist)
	}
	i := lastIndex(hist, HistoryOffline)
	if i < 0 {
		return Notice{}, false
	}
	n := Notice{Kind: NoticeOffline, Machine: m.Name, Since: hist[i].At, LastSeen: m.LastSeen, Why: hist[i].Detail, Tickets: since(hist[i+1:], HistoryTookBack)}
	return n, true
}

// since are the tickets of the entries saying what among hist.
func since(hist []store.MachineHistory, what string) []string {
	out := []string{}
	for _, h := range hist {
		if h.What == what {
			out = append(out, takenTicket(h.Detail))
		}
	}
	return out
}

// lastIndex is the index of the newest entry saying any of whats, -1 for
// none.
func lastIndex(hist []store.MachineHistory, whats ...string) int {
	for i := len(hist) - 1; i >= 0; i-- {
		for _, w := range whats {
			if hist[i].What == w {
				return i
			}
		}
	}
	return -1
}
