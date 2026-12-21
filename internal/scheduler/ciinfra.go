package scheduler

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// How afm treats a check that failed for its infrastructure: it
// is rerun at once, then once more after defaultCIInfraBackoff, and a
// third failure on the same head holds the ticket for the operator. No
// builder ever gets it: there is nothing in the code to fix.
const (
	infraReruns           = 2
	defaultCIInfraBackoff = 2 * time.Minute
)

// CIInfraQuestion begins the decision a ticket is held on when CI keeps
// failing for infrastructure reasons; the reasons follow it.
const CIInfraQuestion = "CI keeps failing for infrastructure reasons: "

// The options of that decision, the first recommended.
const (
	infraOptionRerun = "Re-run the failed jobs"
	infraOptionWait  = "Wait: leave the ticket held and its checks as they are"
)

// StepRerun is the step of applying a decision that reran a held ticket's
// failed CI jobs.
const StepRerun = "rerun"

// whyInfra begins why a check that failed for its infrastructure was rerun;
// the log line saying so follows.
const whyInfra = "its log shows an infrastructure failure, not the code: "

func (s *Scheduler) ciInfraBackoff() time.Duration {
	if s.cfg.CIInfraBackoff > 0 {
		return s.cfg.CIInfraBackoff
	}
	return defaultCIInfraBackoff
}

// infraFailed are the failed Actions checks whose logs show an
// infrastructure failure, each with the line that shows it. For a review
// check a log GitHub would not serve says nothing: its 5xx was
// GitHub's in reading the log, and the review's verdict is in its comment,
// so the check goes to the fix round with that comment.
func infraFailed(st github.CIStatus, reviews []string) ([]github.FailedCheck, map[string]string) {
	var out []github.FailedCheck
	msgs := map[string]string{}
	for _, f := range st.Failed {
		logs := allLogs(f)
		if isReview(f.Name, reviews) {
			logs = readLogs(f)
		}
		msg := github.InfraFailure(logs)
		if f.JobID == 0 || msg == "" || isCriterion(f) {
			continue
		}
		out = append(out, f)
		msgs[f.Name] = msg
	}
	return out, msgs
}

// readLogs is allLogs without the logs GitHub would not serve.
func readLogs(f github.FailedCheck) string {
	var logs []string
	for _, l := range append([]string{f.Log}, relatedLogs(f)...) {
		if !github.IsUnreadLog(l) {
			logs = append(logs, l)
		}
	}
	return strings.Join(logs, "\n")
}

// relatedLogs are the logs of the jobs that failed with f.
func relatedLogs(f github.FailedCheck) []string {
	out := make([]string, len(f.Related))
	for i, j := range f.Related {
		out[i] = j.Log
	}
	return out
}

// ciInfra acts on the checks that failed for their infrastructure, before
// any fix round or decision: each is rerun, the second time on a head only
// once the backoff passed since its failure was seen, and a third failure
// holds the ticket. It reports whether it acted, or waits for the backoff;
// the other failures are judged once these are settled.
func (s *Scheduler) ciInfra(ctx context.Context, l *loop, key string, st github.CIStatus) bool {
	infra, msgs := infraFailed(st, s.cfg.ReviewChecks)
	if len(infra) == 0 {
		return false
	}
	w := l.waiting[key]
	if w.ci.infraSeen == nil {
		w.ci.infra, w.ci.infraSeen = map[string]int{}, map[int64]time.Time{}
	}
	now, ready := time.Now(), true
	for _, f := range infra {
		if _, ok := w.ci.infraSeen[f.JobID]; !ok {
			w.ci.infraSeen[f.JobID] = now
		}
		n := w.ci.infra[f.Name]
		if n >= infraReruns {
			l.waiting[key] = w
			s.holdInfra(ctx, l, key, infra, msgs)
			return true
		}
		if n > 0 && now.Sub(w.ci.infraSeen[f.JobID]) < s.ciInfraBackoff() {
			ready = false
		}
	}
	l.waiting[key] = w
	if ready {
		s.rerunInfra(ctx, l, key, st.HeadSHA, infra, msgs)
	}
	return true
}

// rerunInfra reruns each check that failed for its infrastructure and
// counts it. One that cannot be rerun is logged and tried again next poll.
func (s *Scheduler) rerunInfra(ctx context.Context, l *loop, key, head string, infra []github.FailedCheck, msgs map[string]string) {
	w := l.waiting[key]
	if w.ci.reran == nil {
		w.ci.reran = map[string]int64{}
	}
	why := map[string]string{}
	for _, f := range infra {
		if err := s.lane(key).CI.Rerun(ctx, f.JobID); err != nil {
			s.log.Warn("rerun a check that failed for infrastructure reasons", "ticket", key, "check", f.Name, "err", err)
			l.waiting[key] = w
			return
		}
		w.ci.reran[f.Name] = f.JobID
		w.ci.infra[f.Name]++
		why[f.Name] = fmt.Sprintf("%s%s (rerun %d of %d)", whyInfra, msgs[f.Name], w.ci.infra[f.Name], infraReruns)
	}
	// Written each time: the second rerun on a head is news too.
	w.ci.said = EventCIRerun
	l.waiting[key] = w
	s.ciEvent(ctx, key, EventCIRerun, ciBody{PR: w.pr, Head: head, Checks: checkNames(infra), Why: why, Rule: RuleInfra, Rules: w.ci.rules})
}

// infraReasons are the checks and the lines that show their infrastructure
// failed, as the hold names them.
func infraReasons(infra []github.FailedCheck, msgs map[string]string) string {
	var out []string
	for _, f := range infra {
		out = append(out, f.Name+": "+msgs[f.Name])
	}
	return strings.Join(out, "; ")
}

// holdInfra holds a ticket whose checks failed for infrastructure reasons
// after their reruns, on an operator decision to rerun them or wait. Its
// pull request stays one the run waits on, its checks unread, until the
// decision is answered. With no decisions to file it is held for a person.
func (s *Scheduler) holdInfra(ctx context.Context, l *loop, key string, infra []github.FailedCheck, msgs map[string]string) {
	ctx = context.WithoutCancel(ctx)
	w := l.waiting[key]
	question := CIInfraQuestion + infraReasons(infra, msgs)
	waits := question
	if s.d.Decisions != nil {
		d, err := decision.File(ctx, s.d.Decisions, store.PersonDecision{RunID: s.cfg.RunID, Asker: decision.AskerAfm,
			Kind: store.PersonDecisionOperator, Question: question, Tickets: []string{key}, Hold: []string{key},
			Options: []string{infraOptionRerun, infraOptionWait}, Recommended: 1,
			Reason: fmt.Sprintf("afm reran it %d times on %s and it failed for infrastructure reasons each time; no builder can fix that", infraReruns, w.ci.head)})
		if err != nil {
			s.log.Warn("file the decision on CI failing for infrastructure reasons; the next poll tries again", "ticket", key, "err", err)
			return
		}
		w.ci.held, waits = d.ID, decision.Waits(d)
		l.waiting[key] = w
	} else {
		delete(l.waiting, key)
	}
	s.ciEvent(ctx, key, EventCIHeld, ciBody{PR: w.pr, Head: w.ci.head, Checks: checkNames(infra), Why: msgs, Rules: w.ci.rules})
	s.save(ctx, store.Ticket{Key: key, State: StateHeld, Waits: waits, Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
	s.comment(ctx, key, fmt.Sprintf("afm is holding this ticket: %s\n\nIt reran the failed jobs %d times on the same commit. "+
		"Answer the decision to re-run them, or wait.", question, infraReruns))
	s.log.Warn("CI keeps failing for infrastructure reasons; held", "ticket", key, "pr", w.pr, "reasons", infraReasons(infra, msgs))
}

// rerunChoice is an answer asking for a rerun, as a person words it.
var rerunChoice = regexp.MustCompile(`(?i)\bre-?run\b`)

// rerunsCI reports whether afm carries out d's answer by rerunning the
// failed CI jobs of the tickets it holds, rather than resuming their
// builders: its held tickets' answer chose a rerun. afm's own
// decision on a red base, which holds nothing, is left to the base repair.
func rerunsCI(d store.PersonDecision) bool {
	if d.State != store.PersonDecisionAnswered || d.Answer < 1 || d.Answer > len(d.Options) || len(d.Hold) == 0 {
		return false
	}
	if d.Asker == decision.AskerTicketRequest || d.Asker == decision.AskerIntake {
		return false
	}
	// "after X merges, then merge main and re-run the check" waits
	// for a merge first: applying it now would rerun nothing and leave the
	// ticket held with nothing waiting.
	if len(plan.AnswerOrders(d)) > 0 {
		return false
	}
	return rerunChoice.MatchString(d.Options[d.Answer-1])
}

// waitsOnInfra reports whether d is afm's decision on CI failing for
// infrastructure reasons, answered to wait.
func waitsOnInfra(d store.PersonDecision) bool {
	return d.Asker == decision.AskerAfm && strings.HasPrefix(d.Question, CIInfraQuestion) &&
		d.State == store.PersonDecisionAnswered && !rerunsCI(d)
}

// applyCIReruns carries out, in code, each answered decision that asks to
// rerun its held tickets' failed CI jobs: each held ticket's pull request
// gets its failed jobs rerun and is waited on again, as no builder can
// rerun a GitHub job. afm's own decision answered to wait leaves its
// ticket held for a person. A failed rerun is tried again next poll.
func (s *Scheduler) applyCIReruns(ctx context.Context, l *loop) {
	if s.d.Decisions == nil {
		return
	}
	ds, err := s.unappliedDecisions(ctx)
	if err != nil {
		s.log.Warn("list answered decisions to rerun CI", "err", err)
		return
	}
	for _, d := range ds {
		switch {
		case rerunsCI(d):
			s.applyCIRerun(ctx, l, d)
		case waitsOnInfra(d):
			s.applyInfraWait(ctx, l, d)
		}
	}
}

// applyCIRerun reruns the failed jobs of each ticket d holds whose pull
// request is open, then marks d applied.
func (s *Scheduler) applyCIRerun(ctx context.Context, l *loop, d store.PersonDecision) {
	a := &applying{d: d, tell: map[string][]string{}, changed: map[string][]string{}}
	for _, key := range d.Hold {
		detail, err := s.rerunHeld(ctx, l, key)
		if err != nil {
			s.log.Warn("rerun a held ticket's failed checks; the next poll tries again", "ticket", key, "decision", d.ID, "err", err)
			return
		}
		s.applyStep(ctx, a, key, StepRerun, detail)
		a.changed[key] = append(a.changed[key], detail)
	}
	for _, key := range d.Tickets {
		s.appliedComment(ctx, a, key)
	}
	if err := s.d.Decisions.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
		s.log.Warn("mark the decision applied", "decision", d.ID, "err", err)
	}
	s.log.Info("decision applied by rerunning CI", "decision", d.ID, "by", d.AnsweredBy)
}

// rerunHeld reruns the failed jobs of key's open pull request and waits on
// it again, saying what it did. A ticket with no open pull request, or none
// failed, has nothing to rerun and stays as it is.
func (s *Scheduler) rerunHeld(ctx context.Context, l *loop, key string) (string, error) {
	w, open := l.waiting[key]
	if !open {
		if w, open = s.heldPR(ctx, l, key); !open {
			return "It has no open pull request, so there was no CI to rerun.", nil
		}
	}
	ci := s.lane(key).CI
	if ci == nil {
		return "Its repo has no CI afm reads, so there was nothing to rerun.", nil
	}
	st, err := ci.CIStatus(ctx, w.pr, s.cfg.CIIgnore)
	if err != nil {
		return "", fmt.Errorf("read pull request %d's checks: %w", w.pr, err)
	}
	// Its head starts afresh: the reruns a person asked for count anew.
	w.ci = ciState{rounds: w.ci.rounds, titles: w.ci.titles, head: st.HeadSHA, reran: actionsJobs(st.Failed)}
	jobs := slices.Collect(maps.Values(w.ci.reran))
	if len(jobs) > 0 {
		if err := ci.RerunFailed(ctx, jobs); err != nil {
			return "", fmt.Errorf("rerun pull request %d's failed jobs: %w", w.pr, err)
		}
	}
	l.waiting[key] = w
	l.ciDue = true
	s.save(ctx, store.Ticket{Key: key, State: StateReview, Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
	if len(jobs) == 0 {
		return fmt.Sprintf("No check of pull request %d had failed, so afm waits on its CI again.", w.pr), nil
	}
	why := map[string]string{}
	for _, f := range st.Failed {
		why[f.Name] = "a person chose to re-run it"
	}
	w.ci.said = EventCIRerun
	l.waiting[key] = w
	s.ciEvent(ctx, key, EventCIRerun, ciBody{PR: w.pr, Head: st.HeadSHA, Checks: checkNames(st.Failed), Why: why, Rule: RulePerson})
	return fmt.Sprintf("afm reran the failed jobs of pull request %d (gh run rerun --failed), not the builder, and waits on its CI again.", w.pr), nil
}

// actionsJobs are the failed checks that are GitHub Actions jobs, by name,
// to their job.
func actionsJobs(failed []github.FailedCheck) map[string]int64 {
	out := map[string]int64{}
	for _, f := range failed {
		if f.JobID != 0 {
			out[f.Name] = f.JobID
		}
	}
	return out
}

// applyInfraWait leaves the ticket afm's decision held, held for a person:
// its pull request is no longer one the run waits on.
func (s *Scheduler) applyInfraWait(ctx context.Context, l *loop, d store.PersonDecision) {
	a := &applying{d: d, tell: map[string][]string{}, changed: map[string][]string{}}
	for _, key := range d.Hold {
		if w, ok := l.waiting[key]; ok && w.ci.held == d.ID {
			delete(l.waiting, key)
		}
		detail := "It stays held, its checks as they are, for a person to re-run or resume."
		s.applyStep(ctx, a, key, StepKept, detail)
		a.changed[key] = append(a.changed[key], detail)
		s.appliedComment(ctx, a, key)
	}
	if err := s.d.Decisions.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
		s.log.Warn("mark the decision applied", "decision", d.ID, "err", err)
	}
}

// heldOnInfra reports whether key's pull request waits on afm's decision
// on its infrastructure failures, so its checks are not acted on.
func heldOnInfra(w waitingPR) bool { return w.ci.held != 0 }
