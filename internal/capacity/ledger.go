package capacity

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Ledger is the lock file the check queues on one machine share:
// every afm server's run queue and every agent's hub keeps its own queue,
// and each keeps here the in-stack checks it admitted on the machine and the
// one it has waiting first. So another queue counts the admitted ones
// before admitting its own, never more than fits, and lets a waiting one
// that goes first start before its own. Path is the file, under the afm
// home; the lock is a file beside it. Owner names this queue among them.
// Stale is how long a waiting entry its queue stopped asking for holds its
// place (zero is DefaultStaleWait).
type Ledger struct {
	Path  string
	Owner string
	Stale time.Duration
	pid   int // this process; zero is os.Getpid
}

// DefaultStaleWait is how long a waiting check in the ledger holds its place
// once its queue stops asking for it, as when its server hung: well past
// the queue's polls.
const DefaultStaleWait = 3*DefaultQueueEvery + time.Minute

// LedgerEntry is one check in the ledger: whose, which, what it was
// measured to use, and whether it is admitted or still waits, with its
// rank and since when it waits. Seen is when its queue last asked for a
// waiting one. An entry of a process that is gone is dropped.
type LedgerEntry struct {
	Owner      string    `json:"owner"`
	PID        int       `json:"pid"`
	ID         string    `json:"id"`
	Key        string    `json:"key"`
	Check      string    `json:"check"`
	Stack      string    `json:"stack,omitempty"` // none from an older server
	CoresAvg   float64   `json:"cores_avg"`
	MemoryPeak int64     `json:"memory_peak"`
	Measured   bool      `json:"measured"`
	Waiting    bool      `json:"waiting,omitempty"`
	OpenPR     bool      `json:"open_pr,omitempty"`
	Order      int       `json:"order,omitempty"`
	Since      time.Time `json:"since"`
	Seen       time.Time `json:"seen,omitzero"`
}

// before uses the same age and rank priority as the local queue, then
// the waiting time and identity so every queue agrees on ties.
func (e LedgerEntry) before(o LedgerEntry, now time.Time) bool {
	c := cmp.Or(compareWaiting(now, Rank{OpenPR: e.OpenPR, Order: e.Order}, e.Since,
		Rank{OpenPR: o.OpenPR, Order: o.Order}, o.Since),
		e.Since.Compare(o.Since), cmp.Compare(e.Owner, o.Owner), cmp.Compare(e.PID, o.PID), cmp.Compare(e.ID, o.ID))
	return c < 0
}

func (l *Ledger) self() int { return cmp.Or(l.pid, os.Getpid()) }

func (l *Ledger) mine(e LedgerEntry) bool { return e.Owner == l.Owner && e.PID == l.self() }

// Turn holds the lock while decide, seeing the other queues' admitted and
// waiting checks, says whether this queue's check e may start now. e is
// kept as admitted when it may, else as waiting, in place of this queue's
// entry under e's ID.
func (l *Ledger) Turn(ctx context.Context, e LedgerEntry, decide func(running, waiting []LedgerEntry) bool) error {
	return l.locked(ctx, func(es []LedgerEntry) []LedgerEntry {
		var running, waiting []LedgerEntry
		for _, o := range es {
			switch {
			case l.mine(o):
			case o.Waiting:
				waiting = append(waiting, o)
			default:
				running = append(running, o)
			}
		}
		e.Owner, e.PID, e.Seen = l.Owner, l.self(), time.Now().UTC()
		e.Waiting = !decide(running, waiting)
		es = slices.DeleteFunc(es, func(o LedgerEntry) bool { return l.mine(o) && o.ID == e.ID })
		return append(es, e)
	})
}

// Remove drops this server's check id from the ledger.
func (l *Ledger) Remove(ctx context.Context, id string) error {
	return l.locked(ctx, func(es []LedgerEntry) []LedgerEntry {
		return slices.DeleteFunc(es, func(e LedgerEntry) bool { return l.mine(e) && e.ID == id })
	})
}

// locked reads the ledger under its lock, drops entries of processes that
// are gone and waiting ones nobody asks for, and writes back what change
// returns.
func (l *Ledger) locked(ctx context.Context, change func([]LedgerEntry) []LedgerEntry) error {
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o700); err != nil {
		return fmt.Errorf("make the check ledger's folder: %w", err)
	}
	unlock, err := lockFile(ctx, l.Path+".lock")
	if err != nil {
		return err
	}
	defer unlock()
	es, err := l.read()
	if err != nil {
		return err
	}
	stale := cmp.Or(l.Stale, DefaultStaleWait)
	es = slices.DeleteFunc(es, func(e LedgerEntry) bool {
		return !alive(e.PID) || e.Waiting && time.Since(e.Seen) > stale
	})
	return l.write(change(es))
}

func (l *Ledger) read() ([]LedgerEntry, error) {
	b, err := os.ReadFile(l.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the check ledger: %w", err)
	}
	return decodeLedger(b), nil
}

// decodeLedger reads the ledger's entries. A torn or foreign file is
// started afresh rather than held against every check for good.
func decodeLedger(b []byte) []LedgerEntry {
	var es []LedgerEntry
	if len(b) == 0 || json.Unmarshal(b, &es) != nil {
		return nil
	}
	return es
}

func (l *Ledger) write(es []LedgerEntry) error {
	if es == nil {
		es = []LedgerEntry{}
	}
	b, err := json.Marshal(es)
	if err != nil {
		return fmt.Errorf("write the check ledger: %w", err)
	}
	tmp := l.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("write the check ledger: %w", err)
	}
	if err := os.Rename(tmp, l.Path); err != nil {
		return fmt.Errorf("write the check ledger: %w", err)
	}
	return nil
}
