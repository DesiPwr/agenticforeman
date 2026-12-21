package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Describer rewrites an open pull request's description to the ticket as
// it is now, without a push. A lane's shipper that is one has the
// description follow a change to the criteria or the builder's sections at
// once. *ship.Publisher is one.
type Describer interface {
	// Describe returns whether the description was changed.
	Describe(ctx context.Context, t ship.Ticket, pr int, sections []ship.Section) (bool, error)
}

var _ Describer = (*ship.Publisher)(nil)

// EventPRDescribed says afm rewrote a ticket's pull request description
// without a push, and why. The body is a describedBody.
const EventPRDescribed = "pr_described"

// RuleDescription names the rule that reran a review check that failed on
// a description afm has since rewritten.
const RuleDescription = "description_changed"

// Why afm rewrote a description.
const (
	whyCriteriaChanged = "the ticket's " + criteriaChangedMessage
	whySectionsPrefix  = "the builder wrote its pull request sections: "
)

type describedBody struct {
	PR  int    `json:"pr"`
	Why string `json:"why"`
}

// describe sets t's open pull request's description to the ticket as it is
// now and records why when it changed. One that cannot be written is
// logged: the next push writes it.
func (s *Scheduler) describe(ctx context.Context, t tracker.Ticket, pr int, why string) {
	d, ok := s.lane(t.Key).Shipper.(Describer)
	if !ok || pr == 0 {
		return
	}
	changed, err := d.Describe(ctx, ship.Ticket{Key: t.Key, Title: t.Title, URL: t.URL, Description: t.Description}, pr, s.prSections(ctx, t.Key))
	switch {
	case err != nil && changed:
		// Written, but a heading still repeats: a review reads the new one.
		s.log.Warn("pull request description rewritten with headings still repeated", "ticket", t.Key, "pr", pr, "err", err)
	case err != nil:
		s.log.Warn("rewrite the pull request's description; the next push writes it", "ticket", t.Key, "pr", pr, "err", err)
		return
	}
	if !changed {
		return
	}
	body, err := json.Marshal(describedBody{PR: pr, Why: why})
	if err != nil {
		s.log.Warn("encode a description rewrite", "ticket", t.Key, "err", err)
		return
	}
	s.appendEvent(ctx, store.Event{Kind: EventPRDescribed, Subject: t.Key, Body: string(body)})
	s.log.Info("pull request description rewritten without a push", "ticket", t.Key, "pr", pr, "why", why)
}

// describeSections writes the sections the builder's turn left into its
// pull request's description before the gate and the push.
func (j *job) describeSections(ctx context.Context) {
	var headings []string
	for _, sec := range j.s.prSections(ctx, j.t.Key) {
		headings = append(headings, sec.Heading)
	}
	if len(headings) == 0 {
		return
	}
	j.s.describe(ctx, j.t, j.pr, whySectionsPrefix+strings.Join(headings, ", "))
}

// described is when afm last rewrote key's description in this run without
// a push, and why; zero when it has not.
func (s *Scheduler) described(ctx context.Context, key string) (time.Time, string) {
	evs, err := s.d.Store.ListSubjectEvents(ctx, s.cfg.RunID, key, EventPRDescribed)
	if err != nil {
		s.log.Warn("read the description rewrites", "ticket", key, "err", err)
		return time.Time{}, ""
	}
	if len(evs) == 0 {
		return time.Time{}, ""
	}
	last := evs[len(evs)-1]
	var b describedBody
	if err := json.Unmarshal([]byte(last.Body), &b); err != nil {
		s.log.Warn("decode a description rewrite", "ticket", key, "err", err)
	}
	return last.CreatedAt, b.Why
}

// rerunStaleReviews reruns, once a head, the workflow run of each failed
// review check that finished before afm last rewrote the description: its
// verdict was on the old one, so it is no reason for a fix round, and as
// it reruns only on a push, the ticket would wait on itself.
// Before judging, it reads the ticket again once for each failed review,
// so criteria a person changed meanwhile reach the description first.
// acted says a rerun was asked for, or refused and to be asked again next
// poll, so the rest wait for it.
func (s *Scheduler) rerunStaleReviews(ctx context.Context, l *loop, key string, st github.CIStatus) bool {
	reviews := s.unrerunReviews(l, key, st)
	if len(reviews) == 0 {
		return false
	}
	s.rereadForReviews(ctx, l, key, reviews)
	at, why := s.described(ctx, key)
	if at.IsZero() {
		return false
	}
	var stale []github.FailedCheck
	for _, f := range reviews {
		if !f.Completed.IsZero() && f.Completed.Before(at) {
			stale = append(stale, f)
		}
	}
	if len(stale) == 0 {
		return false
	}
	w := l.waiting[key]
	jobs := make([]int64, len(stale))
	for i, f := range stale {
		jobs[i] = f.JobID
	}
	if err := s.lane(key).CI.RerunFailed(ctx, jobs); err != nil {
		// Still stale: waiting for the next poll, never a fix round.
		s.log.Warn("rerun a review that failed on the old description; the next poll tries again", "ticket", key, "err", err)
		return true
	}
	if w.ci.reran == nil {
		w.ci.reran = map[string]int64{}
	}
	whys := map[string]string{}
	for _, f := range stale {
		w.ci.reran[f.Name] = f.JobID
		whys[f.Name] = fmt.Sprintf("it failed before afm rewrote the pull request's description, so its verdict was on the old one: %s", why)
	}
	// Written each time: a rerun after another on this head is news too.
	w.ci.said = EventCIRerun
	l.waiting[key] = w
	s.ciEvent(ctx, key, EventCIRerun, ciBody{PR: w.pr, Head: st.HeadSHA, Checks: checkNames(stale), Why: whys, Rule: RuleDescription, Rules: w.ci.rules})
	return true
}

// unrerunReviews are st's failed review checks, Actions jobs not rerun on
// this head yet.
func (s *Scheduler) unrerunReviews(l *loop, key string, st github.CIStatus) []github.FailedCheck {
	w := l.waiting[key]
	var out []github.FailedCheck
	for _, f := range st.Failed {
		if _, reran := w.ci.reran[f.Name]; isReview(f.Name, s.cfg.ReviewChecks) && f.JobID != 0 && !f.Cancelled && !reran {
			out = append(out, f)
		}
	}
	return out
}

// rereadForReviews reads the ticket again once for each failed review job;
// a change rewrites the description and is kept for the builder's next
// prompt.
func (s *Scheduler) rereadForReviews(ctx context.Context, l *loop, key string, reviews []github.FailedCheck) {
	w := l.waiting[key]
	fresh := false
	for _, f := range reviews {
		if !w.ci.reread[f.JobID] {
			fresh = true
		}
	}
	if !fresh {
		return
	}
	if w.ci.reread == nil {
		w.ci.reread = map[int64]bool{}
	}
	for _, f := range reviews {
		w.ci.reread[f.JobID] = true
	}
	j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr, attempt: w.attempt}
	j.readTicket(ctx)
	j.keepUntold(ctx)
	w.t = j.t
	l.waiting[key] = w
}
