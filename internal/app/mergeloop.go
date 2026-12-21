package app

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// untilMerged reports whether text holds something until ticket key
// merges: it names key and, later in the same clause, a merge, as in
// "resume it only after the fix merges".
func untilMerged(text, key string) bool {
	re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(key) + `\b[^.;\n]*\bmerg`)
	return re.MatchString(text)
}

// chosenText is what a person answered decision d: the option chosen and
// their note.
func chosenText(d store.PersonDecision) string {
	if d.Answer < 1 || d.Answer > len(d.Options) {
		return d.Note
	}
	return d.Options[d.Answer-1] + " " + d.Note
}

// heldUntilMerged is why ticket held is held until ticket other merges,
// when it is: its newest attempt is held, and its hold, or the answer to a
// decision about it, says it waits for other to merge.
func (b *backend) heldUntilMerged(ctx context.Context, held, other string) (string, bool) {
	t, err := b.st.LatestTicket(ctx, held)
	if err != nil || t.State != scheduler.StateHeld {
		return "", false
	}
	if untilMerged(t.Waits, other) {
		return t.Waits, true
	}
	ds, err := b.st.TicketPersonDecisions(ctx, held)
	if err != nil {
		b.cfg.Log.Warn("read the decisions holding a ticket", "ticket", held, "err", err)
		return "", false
	}
	for _, d := range ds {
		if d.State != store.PersonDecisionAnswered || !slices.Contains(slices.Concat(d.Hold, d.Tickets), held) {
			continue
		}
		if text := chosenText(d); untilMerged(text, other) {
			return fmt.Sprintf("decision %d was answered %q", d.ID, text), true
		}
	}
	return "", false
}

// ticketKey finds the tracker keys a text names.
var ticketKey = regexp.MustCompile(`\b[A-Z][A-Z0-9]*-\d+\b`)

// answerLoop refuses an answer o to decision id that holds one of its
// tickets until another ticket merges while that other already waits for
// it to merge by its plan: neither could ever merge. The refusal
// names both, the contract and the ways out. An answer it cannot read is
// left to decision.Answer to refuse.
func (b *backend) answerLoop(ctx context.Context, id int64, o api.AnswerOptions) error {
	d, err := b.st.PersonDecisionByID(ctx, id)
	if err != nil || d.State != store.PersonDecisionOpen {
		return nil //nolint:nilerr // decision.Answer reads it again and says what failed
	}
	option, rest, ok := tracker.AnswerOption(tracker.AnswerPrefix+" "+o.Option, d.Options)
	if !ok {
		return nil
	}
	text := strings.Join([]string{d.Options[option-1], rest, o.Note}, " ")
	held := d.Hold
	if len(held) == 0 {
		held = d.Tickets
	}
	for _, a := range held {
		for _, other := range slices.Compact(ticketKey.FindAllString(text, -1)) {
			if other == a || !untilMerged(text, other) {
				continue
			}
			if p, ok := b.mergesAfter(ctx, other, a); ok {
				return fmt.Errorf("%w: decision %d: holding %s until %s merges would make them wait on each other: "+
					"%s already waits on %s, which %s, and merges after it. Ways out: merge %s first, ahead of the merge order "+
					"(afm merge %s --ahead-of-order \"<why>\"), then answer; or let %s go first, with an answer that does not wait for %s",
					api.ErrConflict, d.ID, a, other, other, a, producerWhy(p), other, other, a, other)
			}
		}
	}
	return nil
}

// mergesAfter is the producer of ticket key that is ticket producer, by
// the plan of key's newest attempt, while key is still to merge.
func (b *backend) mergesAfter(ctx context.Context, key, producer string) (merge.Producer, bool) {
	t, err := b.st.LatestTicket(ctx, key)
	if err != nil || slices.Contains(endStates, t.State) {
		return merge.Producer{}, false
	}
	p, err := b.approvedPlan(ctx, t.RunID)
	if err != nil {
		b.cfg.Log.Warn("read a run's plan for its merge order", "run", t.RunID, "err", err)
		return merge.Producer{}, false
	}
	for _, pr := range producers(openPR{ticket: t, plan: p}) {
		if pr.Key == producer {
			return pr, true
		}
	}
	return merge.Producer{}, false
}

// circular is o's circular wait, "" when it has none: a ticket o merges
// after by its plan is held until o merges, so neither ever would.
// It says both tickets, why o waits and the ways out.
func (c *cycles) circular(ctx context.Context, o openPR) string {
	for _, p := range producers(o) {
		if hold, ok := c.b.heldUntilMerged(ctx, p.Key, o.ticket.Key); ok {
			return circularWait(o.ticket.Key, p, hold)
		}
	}
	return ""
}

// circularWait says that key waits on producer p while p is held until key
// merges, and the two ways out.
func circularWait(key string, p merge.Producer, hold string) string {
	return fmt.Sprintf("circular wait: it waits on %s, which %s, and %s is held until %s merges (%s); "+
		"break it: merge %s first (afm merge %s --ahead-of-order \"<why>\"), or let %s go first (afm resume %s)",
		p.Key, producerWhy(p), p.Key, key, hold, key, key, p.Key, p.Key)
}
