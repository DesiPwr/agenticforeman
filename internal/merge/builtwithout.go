package merge

import (
	"context"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// Joined says when a ticket joined its run after planning; false for one
// planned with the run, or whose joining was not recorded.
type Joined func(ctx context.Context, key string) (time.Time, bool)

// WithJoined sets when tickets joined the run, so a ticket that joined
// after its producer started building, and was built and tested without
// it, does not wait for it.
func (m *Merger) WithJoined(j Joined) *Merger {
	m.joined = j
	return m
}

// Skip is a producer a ticket's merge did not wait for, and why, so the
// merge line can name it.
type Skip struct {
	Producer string
	Surface  string
	Why      string
}

// String is the skip as the merge line says it: "DEV-1 (produces api):
// <why>".
func (s Skip) String() string {
	return fmt.Sprintf("%s (produces %s): %s", s.Producer, s.Surface, s.Why)
}

// builtWithout says why key need not wait for producer pr, or "" when it
// must. A ticket can join a run while a producer is building, and
// afm merge would hold it for the producer's surface though it was branched
// from main and green there: nothing of the producer was in it, so the wait
// protected nothing and kept main red. A ticket skips its producer only
// when all of these hold: it joined the run after the producer started
// building, so it was not planned to be built on it; its pull request's
// CI passed on its base's tip; and its head does not hold the producer's
// pull request head. Any read that fails keeps the wait.
func (m *Merger) builtWithout(ctx context.Context, runID int64, key string, pr Producer) string {
	if m.joined == nil || pr.Surface == "" {
		return ""
	}
	joined, ok := m.joined(ctx, key)
	if !ok {
		return ""
	}
	prod, err := m.tickets.GetTicket(ctx, runID, pr.Key)
	if err != nil || prod.StartedAt.IsZero() || !prod.StartedAt.Before(joined) {
		return ""
	}
	p, ok := m.greenOnTip(ctx, runID, key)
	if !ok || m.holds(ctx, p, prod.PR) {
		return ""
	}
	return fmt.Sprintf("%s joined the run after %s started building, and its CI passed on %s's tip without %s's code",
		key, pr.Key, p.BaseRef, pr.Key)
}

// greenOnTip is key's open pull request when its CI passed on a head
// holding its base's tip.
func (m *Merger) greenOnTip(ctx context.Context, runID int64, key string) (github.Pull, bool) {
	t, err := m.tickets.GetTicket(ctx, runID, key)
	if err != nil || t.PR == 0 {
		return github.Pull{}, false
	}
	p, err := m.host.Pull(ctx, t.PR)
	if err != nil || p.State != github.Open || p.BaseRef == "" {
		return github.Pull{}, false
	}
	ch, err := m.host.Checks(ctx, p.HeadSHA)
	if err != nil || ch.Total == 0 || ch.Pending > 0 || !ch.Passed() {
		return github.Pull{}, false
	}
	b, err := ReadBase(ctx, m.host, p)
	if err != nil || b.Tip == "" || b.Behind != 0 {
		return github.Pull{}, false
	}
	return p, true
}

// holds reports whether pull request p's head holds the head of pull
// request n, the producer's; one with none (not opened yet) it cannot. A
// read that fails counts as holding it.
func (m *Merger) holds(ctx context.Context, p github.Pull, n int) bool {
	if n == 0 {
		return false
	}
	prod, err := m.host.Pull(ctx, n)
	if err != nil {
		return true
	}
	if prod.HeadSHA == "" {
		return false
	}
	behind, err := m.host.Behind(ctx, prod.HeadSHA, p.HeadSHA)
	return err != nil || behind == 0
}
