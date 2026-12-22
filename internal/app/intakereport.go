package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// The intake events of a new version: what afm recommends for each changed
// clause, as a JSON list of api.ClauseReport, and that a person decided on a
// version that proposed nothing.
const (
	eventDeltaReport    = "delta_report"
	eventVersionDecided = "version_decided"
)

// deltaReport says, for each changed, added and removed clause of d, who
// carries it and whether it needs a new ticket. It reads the tracker only.
func (b *backend) deltaReport(ctx context.Context, name, from, to string, d intake.Delta, s intake.Settled,
	carriers map[string][]string) []api.ClauseReport {
	ans := deltaAnswer(name, from, to, d, nil)
	out := []api.ClauseReport{}
	add := func(old, upd *api.Clause) { out = append(out, b.clauseReport(ctx, old, upd, s, carriers)) }
	for _, c := range ans.Changed {
		add(&c.Old, &c.New)
	}
	for _, c := range ans.Added {
		add(nil, &c)
	}
	for _, c := range ans.Removed {
		add(&c, nil)
	}
	return out
}

// clauseReport is the report on one clause: old is nil when it was added,
// upd when it was removed.
func (b *backend) clauseReport(ctx context.Context, old, upd *api.Clause, s intake.Settled,
	carriers map[string][]string) api.ClauseReport {
	r := api.ClauseReport{Old: old, New: upd}
	var id string
	var tickets []string
	if old != nil {
		id = old.ID
		tickets = slices.Clone(carriers[old.ID])
	}
	if upd != nil {
		id = upd.ID
		for _, c := range s.Carry {
			if c.Clause == upd.ID {
				tickets = append(tickets, c.Ticket)
			}
		}
	}
	slices.Sort(tickets)
	r.Tickets = orEmpty(slices.Compact(tickets))
	if why, ok := s.Why[id]; ok {
		r.Recommendation, r.Why = api.RecommendNoWork, why
	} else if left, ok := s.Replaced[id]; ok {
		// The new statement is built elsewhere; what these tickets carried is
		// gone, so they are judged as a removal.
		var why string
		r.Recommendation, why = b.recommend(ctx, left, true)
		r.Why = "another ticket carries the new statement; " + why
	} else {
		r.Recommendation, r.Why = b.recommend(ctx, r.Tickets, upd == nil)
	}
	return r
}

// recommend is what a clause nothing has settled needs, given the tickets
// carrying it: a ticket not started is edited where it is, and only work
// started or finished needs a new one.
func (b *backend) recommend(ctx context.Context, tickets []string, removed bool) (string, string) {
	if len(tickets) == 0 {
		if removed {
			return api.RecommendNoWork, "no ticket carries it"
		}
		return api.RecommendNewTicket, "no ticket carries it"
	}
	var waiting, begun []string
	for _, key := range tickets {
		if b.started(ctx, key) {
			begun = append(begun, key)
		} else {
			waiting = append(waiting, key)
		}
	}
	switch {
	case removed && len(begun) > 0:
		return api.RecommendNewTicket, "work on " + strings.Join(begun, ", ") + " was started or finished on what was removed"
	case removed:
		return api.RecommendNoWork, strings.Join(waiting, ", ") + " is not started; approving proposes dropping its criterion"
	case len(waiting) > 0:
		return api.RecommendNoWork, strings.Join(waiting, ", ") + " carries it and is not started; approving rewrites its criteria"
	}
	return api.RecommendNewTicket, "work on " + strings.Join(begun, ", ") + " was started or finished on the old wording"
}

// started says whether work on key has begun, by the tracker's status and
// afm's own record. A tracker that cannot be read leaves the record alone to
// say.
func (b *backend) started(ctx context.Context, key string) bool {
	tk := tracker.Ticket{Key: key}
	if ed, err := b.cfg.Editor(); err == nil {
		if got, err := ed.Get(ctx, key); err == nil {
			tk.Status = got.Status
		}
	}
	st, _, err := b.stageOf(ctx, tk)
	if err != nil {
		b.cfg.Log.Warn("find how far a ticket is", "ticket", key, "err", err)
		return true
	}
	return st != notStarted
}

func (b *backend) saveReport(ctx context.Context, id int64, report []api.ClauseReport) error {
	body, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("keep intake %d's report: %w", id, err)
	}
	if _, err := b.st.AppendIntakeEvent(ctx, store.IntakeEvent{IntakeID: id, Kind: eventDeltaReport, Subject: "afm", Body: string(body)}); err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	return nil
}

// markDecided records that a person, or an epic set to apply changes without
// asking, has decided on the new version d, once. A version taken in whole
// has nothing to record.
func (b *backend) markDecided(ctx context.Context, d store.IntakeDoc, by, said string) error {
	if d.DeltaFrom == "" {
		return nil
	}
	_, decided, err := b.versionRecord(ctx, d.ID)
	if err != nil || decided {
		return err
	}
	ev := store.IntakeEvent{IntakeID: d.ID, Kind: eventVersionDecided, Subject: cmpBy(by), Body: said}
	if _, err := b.st.AppendIntakeEvent(ctx, ev); err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	return nil
}

// versionRecord is the report kept for intake id, empty when none was, and
// whether a person has decided on a version that proposed nothing.
func (b *backend) versionRecord(ctx context.Context, id int64) ([]api.ClauseReport, bool, error) {
	evs, err := b.st.ListIntakeEvents(ctx, id, 0)
	if err != nil {
		return nil, false, err //nolint:wrapcheck // the store says what it was doing
	}
	report, decided := []api.ClauseReport{}, false
	for _, ev := range evs {
		switch ev.Kind {
		case eventDeltaReport:
			if err := json.Unmarshal([]byte(ev.Body), &report); err != nil {
				return nil, false, fmt.Errorf("read intake %d's report: %w", id, err)
			}
		case eventVersionDecided:
			decided = true
		}
	}
	return report, decided, nil
}

// reportText is a report as the inbox item lists it: each clause with what
// it said, what it says now, who carries it and what afm recommends.
func reportText(report []api.ClauseReport) string {
	var b strings.Builder
	for _, r := range report {
		c := r.New
		if c == nil {
			c = r.Old
		}
		carried := "no ticket"
		if len(r.Tickets) > 0 {
			carried = strings.Join(r.Tickets, ", ")
		}
		fmt.Fprintf(&b, "\n\n%s (%s): %s, %s", c.ID, carried, r.Recommendation, r.Why)
		if r.Old != nil {
			fmt.Fprintf(&b, "\n  was: %s", clauseWords(*r.Old))
		}
		if r.New != nil {
			fmt.Fprintf(&b, "\n  now: %s", clauseWords(*r.New))
		}
	}
	return b.String()
}

func clauseWords(c api.Clause) string {
	return intake.Wording(intake.Clause{Label: c.Label, Text: c.Text})
}
