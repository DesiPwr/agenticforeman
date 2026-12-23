package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// CI reads a pull request's checks on its head commit, but for those
// ignored, reruns a failed GitHub Actions job and reads the comment a
// failed review check's workflow wrote on the pull request. *github.Client
// is one.
type CI interface {
	CIStatus(ctx context.Context, pr int, ignore []string) (github.CIStatus, error)
	Rerun(ctx context.Context, jobID int64) error
	RerunFailed(ctx context.Context, jobIDs []int64) error
	ReviewComment(ctx context.Context, pr int, check github.FailedCheck) (string, error)
}

// Events the CI gate writes to the run's stream, each about a ticket. The
// body is a ciBody.
const (
	EventCIPending  = "ci_pending"   // a check is still running, or a required one not reported
	EventCIPassed   = "ci_passed"    // every check not ignored passed
	EventCIFailed   = "ci_failed"    // a failure counted as real
	EventCIRerun    = "ci_rerun"     // failed checks rerun before a fix round is spent
	EventCIFixRound = "ci_fix_round" // the builder is fixing the failure
	EventCIStalled  = "ci_stalled"   // still red after the fix rounds
	EventCIRetitle  = "ci_retitle"   // a check refused the title; afm corrected it and ran the check again
	EventCIHeld     = "ci_held"      // held for the operator: infrastructure failures outlasting its reruns, or its Reason
)

// CIEventKinds are every CI event kind, for reading a ticket's CI history.
var CIEventKinds = []string{EventCIPending, EventCIPassed, EventCIFailed, EventCIRerun, EventCIFixRound, EventCIStalled, EventCIRetitle, EventCIHeld,
	EventCINone}

// Where a ticket's pull request stands in CI, as CIState reports it.
const (
	CIPending   = "pending"
	CIPassed    = "passed"
	CIFailed    = "failed"
	CIRerunning = "rerunning"
	CIFixing    = "fixing"
	CIStalled   = "stalled"
	CIRetitled  = "retitled"
	CIHeld      = "held"
)

var ciStates = map[string]string{
	EventCIPending: CIPending, EventCIPassed: CIPassed, EventCIFailed: CIFailed,
	EventCIRerun: CIRerunning, EventCIFixRound: CIFixing, EventCIStalled: CIStalled, EventCIRetitle: CIRetitled,
	EventCIHeld: CIHeld, EventCINone: CINone,
}

// CIState reads a ticket's CI events, oldest first, and returns where its
// pull request stands now and how many fix rounds it has had. The events are
// the record, so a UI and afm agree without a second copy kept in step.
func CIState(evs []store.Event) (string, int) {
	state, rounds := "", 0
	for _, e := range evs {
		st, ok := ciStates[e.Kind]
		if !ok {
			continue
		}
		state = st
		if e.Kind == EventCIFixRound {
			rounds++
		}
	}
	return state, rounds
}

// PassedOn reads a ticket's CI events, oldest first, and reports whether
// the run's last CI event on head is ci_passed, and when it was written.
// That verdict counts only the checks the run does not ignore and holds
// QA's criteria for the CI step, so it is afm's own word that CI passed
// on that head.
func PassedOn(evs []store.Event, head string) (time.Time, bool) {
	if head == "" {
		return time.Time{}, false
	}
	var last store.Event
	for _, e := range evs {
		if _, ok := ciStates[e.Kind]; !ok {
			continue
		}
		var b ciBody
		if json.Unmarshal([]byte(e.Body), &b) == nil && b.Head == head {
			last = e
		}
	}
	if last.Kind != EventCIPassed {
		return time.Time{}, false
	}
	return last.CreatedAt, true
}

// VerdictChecks reads a ticket's CI events, oldest first, and returns what
// the last passed verdict on head says of its checks: those it counted,
// and those the run leaves out, its ci.ignore list and any it marked
// ignored. A verdict written before afm kept the list has only the latter.
func VerdictChecks(evs []store.Event, head string) (counted, ignored []string) {
	for _, e := range slices.Backward(evs) {
		if e.Kind != EventCIPassed {
			continue
		}
		var b ciBody
		if json.Unmarshal([]byte(e.Body), &b) != nil || b.Head != head {
			continue
		}
		ignored = slices.Clone(b.Ignore)
		for _, r := range b.Results {
			if r.Ignored {
				ignored = append(ignored, r.Name)
			} else {
				counted = append(counted, r.Name)
			}
		}
		return counted, ignored
	}
	return nil, nil
}

// CIReason reads a ticket's CI events, oldest first, and returns what the
// last one says about how its checks were judged: empty unless the branch
// rules could not be read.
func CIReason(evs []store.Event) string {
	for _, e := range slices.Backward(evs) {
		if _, ok := ciStates[e.Kind]; !ok {
			continue
		}
		var b ciBody
		if json.Unmarshal([]byte(e.Body), &b) != nil || b.Rules == "" {
			return ""
		}
		return "branch rules not readable, so a required check not reported yet is not waited for: " + b.Rules
	}
	return ""
}

// ciBody is a CI event's body. Kept is where a stalled ticket's work is,
// Rules GitHub's reason when it would not show the branch rules, Why, for
// a rerun or a fix round, why each check got one, Logs the job logs a fix
// round sent the builder, and Results, for a verdict (pending, passed or
// failed), every check on the head with its result, and Ignore, for a
// passed one, the run's ci.ignore list. Title is the title a retitle set. Rule, for a rerun, names the rule that decided it, Tests
// the failing tests of each check it was decided on, and Attempt which
// rerun on the head it is. NoChecks
// marks a pending verdict on a head with no check at all, and Reason and
// Allowed are a ci_none's: why, and whether CI then passed.
type ciBody struct {
	Title    string              `json:"title,omitempty"`
	PR       int                 `json:"pr"`
	Head     string              `json:"head"`
	Checks   []string            `json:"checks,omitempty"`
	Round    int                 `json:"round,omitempty"`
	Kept     string              `json:"kept,omitempty"`
	Rules    string              `json:"rules,omitempty"`
	Why      map[string]string   `json:"why,omitempty"`
	Rule     string              `json:"rule,omitempty"`
	Tests    map[string][]string `json:"tests,omitempty"`
	Attempt  int                 `json:"attempt,omitempty"`
	Logs     []CILog             `json:"logs,omitempty"`
	Results  []CIResult          `json:"results,omitempty"`
	Ignore   []string            `json:"ignore,omitempty"`
	NoChecks bool                `json:"no_checks,omitempty"`
	Reason   string              `json:"reason,omitempty"`
	Allowed  bool                `json:"allowed,omitempty"`
}

// CIResult is one check a CI verdict was made from: its name, its result
// (passed, failed or pending) and whether the pack or project ignores it,
// in which case it did not count.
type CIResult struct {
	Name    string `json:"name"`
	Result  string `json:"result"`
	Ignored bool   `json:"ignored,omitempty"`
}

// verdicts are the CI events that say where the checks stand.
var verdicts = []string{EventCIPending, EventCIPassed, EventCIFailed}

// CIResults reads a ticket's CI events, oldest first, and returns the
// checks its last verdict was made from, so a page can show why CI passed
// or failed. A verdict written before afm listed them has none.
func CIResults(evs []store.Event) []CIResult {
	for _, e := range slices.Backward(evs) {
		if !slices.Contains(verdicts, e.Kind) {
			continue
		}
		var b ciBody
		if json.Unmarshal([]byte(e.Body), &b) != nil {
			return nil
		}
		return b.Results
	}
	return nil
}

// ciResults are the checks a verdict on st is made from.
func ciResults(st github.CIStatus) []CIResult {
	var out []CIResult
	for _, c := range st.Checks {
		out = append(out, CIResult{Name: c.Name, Result: c.Result, Ignored: c.Ignored})
	}
	return out
}

// The rules that decide a rerun, as its event names them.
const (
	RuleCancelled = "cancelled_run"             // its run was cancelled before it finished
	RuleInfra     = "infrastructure_failure"    // its log shows an infrastructure failure
	RuleFlaky     = "log_names_no_changed_file" // no blocking verdict, and its log names no changed file
	RulePerson    = "operator_decision"         // a person chose to re-run it
	// RuleOutsideChange (cioutside.go): its failing Go tests are outside the change.
)

// The actions CIActions reports.
const (
	CIActionRerun    = "rerun"
	CIActionFixRound = "fix_round"
)

// CIAction is one rerun or fix round on a ticket's pull request: the head
// it was for, the round (a fix round's, from 1), each check with why and,
// for a fix round, the job logs the builder was sent. Rule, for a rerun,
// names the rule that decided it, and Attempt which rerun on the head it is.
type CIAction struct {
	Action  string    `json:"action"`
	Head    string    `json:"head"`
	Round   int       `json:"round,omitempty"`
	Checks  []CICheck `json:"checks"`
	Logs    []CILog   `json:"logs,omitempty"`
	Rule    string    `json:"rule,omitempty"`
	Attempt int       `json:"attempt,omitempty"`
	At      time.Time `json:"at"`
}

// CICheck is one check a rerun or fix round was for, why it got that and,
// for a rerun decided on them, its failing tests.
type CICheck struct {
	Name  string   `json:"name"`
	Why   string   `json:"why,omitempty"`
	Tests []string `json:"tests,omitempty"`
}

// CILog is one job's log a fix round sent the builder. For is the failed
// required check it was sent to explain, when it is another job in that
// check's workflow run rather than the check itself.
type CILog struct {
	Check string `json:"check"`
	Job   int64  `json:"job"`
	For   string `json:"for,omitempty"`
	// Unread is why afm could not read the log, gh's words, when it could
	// not: the builder was sent that rather than the log.
	Unread string `json:"unread,omitempty"`
}

// CIActions reads a ticket's CI events, oldest first, and returns its
// reruns and fix rounds.
func CIActions(evs []store.Event) []CIAction {
	var out []CIAction
	for _, e := range evs {
		action := map[string]string{EventCIRerun: CIActionRerun, EventCIFixRound: CIActionFixRound}[e.Kind]
		var b ciBody
		if action == "" || json.Unmarshal([]byte(e.Body), &b) != nil {
			continue
		}
		a := CIAction{Action: action, Head: b.Head, Round: b.Round, Logs: b.Logs, Rule: b.Rule, Attempt: b.Attempt, At: e.CreatedAt}
		for _, name := range b.Checks {
			a.Checks = append(a.Checks, CICheck{Name: name, Why: b.Why[name], Tests: b.Tests[name]})
		}
		out = append(out, a)
	}
	return out
}

// sentLogs are the logs a fix prompt carries for failed: each Actions
// check's own, then the other failed jobs of its workflow run.
func sentLogs(failed []github.FailedCheck) []CILog {
	var out []CILog
	for _, f := range failed {
		if f.JobID == 0 {
			continue
		}
		out = append(out, CILog{Check: f.Name, Job: f.JobID, Unread: github.UnreadWhy(f.Log)})
		for _, j := range f.Related {
			out = append(out, CILog{Check: j.Name, Job: j.JobID, For: f.Name, Unread: github.UnreadWhy(j.Log)})
		}
	}
	return out
}

// defaultCIRounds is how many fix rounds a red CI gets before the ticket
// stalls, as the review gate's rounds.
const defaultCIRounds = 2

// ciState is what the CI gate remembers of one open pull request. rounds
// and readErr last for the ticket; the rest is about head, and is cleared
// when the head moves.
type ciState struct {
	rounds  int
	readErr string // the last read's error, so each new one is logged once
	head    string
	said    string           // the event last written for head, so each is written once
	reran   map[string]int64 // checks rerun on head, by name, to the job that had failed
	rules   string           // why the branch rules could not be read, if they could not
	// steps are the criteria QA left for the CI step, read once a head
	// (stepRead), from the gate run that pushed it.
	steps    []review.CIStep
	stepRead bool
	// titles are the pull request titles afm replaced, kept for the ticket:
	// a check rerun on its old event may name the old one. told are the
	// naming failures the person was told of on head.
	titles []string
	told   []string
	// infra counts the reruns of each check that failed for infrastructure
	// reasons on head, and infraSeen is when each such failed job was first
	// read, for the backoff before the second. held is afm's decision the
	// ticket is held on once they keep failing, until it is answered.
	infra     map[string]int
	infraSeen map[int64]time.Time
	held      int64
	// verdicts are the comments, by check, whose review verdict names a
	// blocking finding, read once for each failed job (verdictRead).
	verdicts    map[string]string
	verdictRead map[int64]bool
	// commented says, for each failed review read while other checks still
	// ran, by name and job, whether it left a comment while it ran
	// (reviewsCommented).
	commented map[string]bool
	// noneSince is when head was first read with no check at all since its
	// last read with one, and none
	// that afm decided its repo reports none. noneWaits is what
	// the ticket was last recorded waiting for meanwhile, kept for the
	// ticket so a new head clears it.
	noneSince time.Time
	none      bool
	noneWaits string
	// reread are the failed review jobs the ticket was read again for.
	reread map[int64]bool
	// flaky counts the reruns of each check on head as flaky or as failing
	// outside the change, and outside is, by failed job, whether its
	// failing tests are outside the change.
	flaky   map[string]int
	outside map[int64]outsideVerdict
}

func (s *Scheduler) ciRounds() int {
	if s.cfg.CIRounds > 0 {
		return s.cfg.CIRounds
	}
	return defaultCIRounds
}

// checkCI reads each open pull request's required checks once a poll, and
// acts on a completed failure: a rerun when it looks unrelated to the
// change, else a fix round, else, once the rounds are spent, a stall.
func (s *Scheduler) checkCI(ctx context.Context, l *loop) {
	if !l.ciDue || l.stopErr != nil {
		return
	}
	l.ciDue = false
	for _, key := range slices.Sorted(maps.Keys(l.waiting)) {
		s.checkPRCI(ctx, l, key)
	}
}

// checkPRCI reads one open pull request's checks in its repo; a repo with
// no CI client waits for a person.
func (s *Scheduler) checkPRCI(ctx context.Context, l *loop, key string) {
	w, ci := l.waiting[key], s.lane(key).CI
	// A fix round waits for a builder only while this read still asks for
	// one (mayFixCI); one whose checks could not be read keeps its place.
	queued := l.unqueueFix(fixFromCI, key)
	// A pull request that conflicts with the base gets the base merged in
	// first, which runs CI again.
	if ci == nil || len(w.conflicts) > 0 {
		return
	}
	// Its merge is under way: its checks are not acted on meanwhile.
	if _, ok := s.mergeUnderWay(l, key); ok {
		return
	}
	// Held on afm's decision about its infrastructure failures: nothing is
	// done about its checks until a person answers it.
	if heldOnInfra(w) {
		return
	}
	// A failed read is tried again next poll, but logged only when its error
	// changes: the same one every 30 seconds buries everything else.
	st, err := ci.CIStatus(ctx, w.pr, s.cfg.CIIgnore)
	if err != nil {
		l.queueFix(fixFromCI, key, queued)
		if k := readErrKey(err); k != w.ci.readErr {
			s.log.Warn("read CI checks", "ticket", key, "pr", w.pr, "err", err)
			w.ci.readErr = k
			l.waiting[key] = w
		}
		return
	}
	w.ci.readErr = ""
	if st.HeadSHA != w.ci.head {
		w.ci = ciState{rounds: w.ci.rounds, titles: w.ci.titles, noneWaits: w.ci.noneWaits, head: st.HeadSHA}
	}
	w.ci.rules = st.RulesUnreadable
	if !noChecks(st) {
		// A read with a check ends the stretch with none: a later empty read
		// on the same head starts the grace again rather than counting from
		// the first one, which busy runners make likely.
		w.ci.noneSince = time.Time{}
	}
	l.waiting[key] = w
	if st.RulesUnreadable != "" && !l.rulesWarned {
		l.rulesWarned = true
		s.log.Warn("branch rules not readable, so a required check not reported yet is not waited for", "err", st.RulesUnreadable)
	}
	if reviews, ok := reviewsToActOn(st, s.cfg.ReviewChecks); ok && s.reviewsCommented(ctx, l, key, reviews.Failed) {
		s.ciFailed(ctx, l, key, reviews)
		return
	}
	if noChecks(st) {
		s.ciNoChecks(ctx, l, key, st)
		return
	}
	s.noChecksWaits(ctx, l, key, "")
	switch {
	case len(st.Pending) > 0:
		s.ciSay(ctx, l, key, EventCIPending, ciBody{Checks: st.Pending, Results: ciResults(st)})
	case len(st.Failed) == 0:
		s.ciPassed(ctx, l, key, st)
	default:
		s.ciFailed(ctx, l, key, st)
	}
}

// ciPassed checks the criteria QA left for the CI step against a head whose
// checks all passed: one that does not hold is a failure like any other. A
// failed read of them is tried again next poll rather than taken as none.
func (s *Scheduler) ciPassed(ctx context.Context, l *loop, key string, st github.CIStatus) {
	steps, err := s.ciStep(ctx, l, key)
	if err != nil {
		s.log.Warn("check criteria at the CI step", "ticket", key, "err", err)
		return
	}
	var local localChecks
	if hasCheck(steps) {
		local = s.localChecksOf(ctx, key, l.waiting[key].sb.Dir)
	}
	if step, ok := unrunnable(steps, st, local, s.runnableChecks(key)); ok {
		s.holdUnrunnable(ctx, l, key, step)
		return
	}
	if failed := ciStepFailures(steps, st, local); len(failed) > 0 {
		st.Failed = failed
		s.ciFailed(ctx, l, key, st)
		return
	}
	if l.ciWaits[key] != "" {
		// Green without its round: nothing waits any more.
		delete(l.ciWaits, key)
		if err := s.d.Store.SetTicketWaits(context.WithoutCancel(ctx), s.cfg.RunID, key, ""); err != nil {
			s.log.Warn("clear why a CI fix round waited", "ticket", key, "err", err)
		}
	}
	was := l.waiting[key].ci.said
	s.ciSay(ctx, l, key, EventCIPassed, ciBody{Results: ciResults(st), Ignore: s.cfg.CIIgnore})
	if was != EventCIPassed {
		s.markReady(ctx, key)
	}
}

// markReady has the ticket's draft marked ready once its CI passed, in a
// run that never stopped and one continued after a restart alike, so it
// does not wait for the next sweep. One that fails is logged:
// the sweep tries again.
func (s *Scheduler) markReady(ctx context.Context, key string) {
	if s.d.Readier == nil {
		return
	}
	if err := s.d.Readier.MarkReady(ctx, key); err != nil {
		s.log.Warn("mark the draft ready once CI passed; the sweep tries again", "ticket", key, "err", err)
	}
}

// readErrKey is what makes a CI read error the same one as the last. A rate
// limit's text counts down to its reset on every read, so only GitHub's
// message tells two apart.
func readErrKey(err error) string {
	var rl *github.RateLimitError
	if errors.As(err, &rl) {
		return "rate limit: " + rl.Message
	}
	return err.Error()
}

// ciSay writes a CI event for the pull request's head once.
func (s *Scheduler) ciSay(ctx context.Context, l *loop, key, kind string, b ciBody) {
	w := l.waiting[key]
	// A head with no check yet says so apart from one whose checks run, so
	// the wait is told again once a check appears.
	said := kind
	if b.NoChecks {
		said += "/no_checks"
	}
	if w.ci.said == said {
		return
	}
	w.ci.said = said
	l.waiting[key] = w
	b.PR, b.Head, b.Rules = w.pr, w.ci.head, w.ci.rules
	s.ciEvent(ctx, key, kind, b)
}

func (s *Scheduler) ciEvent(ctx context.Context, key, kind string, b ciBody) {
	body, err := json.Marshal(b)
	if err == nil {
		_, err = s.d.Store.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: s.cfg.RunID, Kind: kind, Subject: key, Body: string(body)})
	}
	if err != nil {
		s.log.Warn("record CI event", "ticket", key, "kind", kind, "err", err)
	}
	s.log.Info("CI", "ticket", key, "event", kind, "pr", b.PR, "checks", b.Checks, "round", b.Round)
}

// rerunFailures reruns failed checks before a fix round when they may pass
// alone, and says whether it did. The operator's re-run switch
// turns it off, so every failure goes straight to a fix round.
func (s *Scheduler) rerunFailures(ctx context.Context, l *loop, key string, st github.CIStatus) bool {
	if s.cfg.RerunFailed != nil && !s.cfg.RerunFailed(ctx) {
		return false
	}
	if rerun := rerunnable(l.waiting[key].ci, st, s.cfg.ReviewChecks); len(rerun) == len(st.Failed) {
		s.rerun(ctx, l, key, rerun, whyFlaky, RuleFlaky)
		return true
	}
	// Failing Go tests the branch cannot reach are rerun up to twice before
	// a builder is sent to fix what it did not break.
	return s.rerunOutside(ctx, l, key, st)
}

// ciFailed acts on a head whose required checks all completed, some failed.
func (s *Scheduler) ciFailed(ctx context.Context, l *loop, key string, st github.CIStatus) {
	w := l.waiting[key]
	for _, f := range st.Failed {
		if job, ok := w.ci.reran[f.Name]; ok && job == f.JobID {
			return // the rerun asked for has not begun yet
		}
	}
	// A cancelled run did not finish, so it says nothing about the code: it
	// is run again before anything else is judged, never sent to a builder.
	if cancelled := cancelledToRerun(w.ci, st); len(cancelled) > 0 {
		s.rerun(ctx, l, key, cancelled, whyCancelled, RuleCancelled)
		return
	}
	// A review that judged a description afm has rewritten since is run
	// again, not sent to the builder.
	if s.rerunStaleReviews(ctx, l, key, st) {
		return
	}
	// A check whose review verdict is blocking failed on its findings,
	// whatever its log says: it is never rerun.
	s.readVerdicts(ctx, l, key, st)
	w = l.waiting[key]
	// A check that failed for its infrastructure is rerun by afm, then held
	// for the operator: no builder can fix GitHub's 502.
	if s.ciInfra(ctx, l, key, withoutVerdicts(w.ci, st)) {
		return
	}
	// A check refusing the title or branch name is afm's to act on, never
	// the builder's: it fixes code.
	rest, acted := s.ciNaming(ctx, l, key, st)
	if acted {
		return
	}
	if len(rest) == 0 {
		s.ciSay(ctx, l, key, EventCIFailed, ciBody{Checks: checkNames(st.Failed), Results: ciResults(st)})
		return
	}
	st.Failed = rest
	w = l.waiting[key]
	names := checkNames(st.Failed)
	if s.rerunFailures(ctx, l, key, st) {
		return
	}
	w = l.waiting[key]
	s.ciSay(ctx, l, key, EventCIFailed, ciBody{Checks: names, Results: ciResults(st)})
	if w.ci.rounds >= s.ciRounds() {
		delete(l.waiting, key)
		l.inflight[key] = true
		go func() { l.results <- s.stallCI(ctx, w, names) }()
		return
	}
	if !s.mayFixCI(ctx, l, key) {
		// A round moved to a worker for plan usage is a round all the
		// same: recorded and counted, so the round cap still holds.
		if _, still := l.waiting[key]; !still && l.moved[key] != nil {
			s.ciFixRound(ctx, w, st, names, l.moved[key])
		}
		return
	}
	delete(l.waiting, key)
	delete(l.awaiting, key)
	l.inflight[key] = true
	round, notes := s.ciFixRound(ctx, w, st, names, nil)
	rctx := l.stoppableRound(ctx, key)
	go func() {
		s.keepCILogs(rctx, key, w.pr, st.HeadSHA, st.Failed)
		l.results <- s.fixCI(rctx, w, st.Failed, notes, round)
	}()
}

// ciFixRound records w's next CI fix round on st's failures and returns
// its number and the notes from outside it. m, the turn moved for plan
// usage when it is one, counts the round for when its result comes back.
func (s *Scheduler) ciFixRound(ctx context.Context, w waitingPR, st github.CIStatus, names []string, m *movedTurn) (int, map[string]string) {
	key := w.t.Key
	round := w.ci.rounds + 1
	notes := outsideNotes(w.ci, st.Failed)
	why := map[string]string{}
	for _, f := range st.Failed {
		why[f.Name] = cmp.Or(notes[f.Name], fixWhy(w.ci, st, f, s.cfg.ReviewChecks), whyWithOthers)
	}
	s.ciEvent(ctx, key, EventCIFixRound, ciBody{PR: w.pr, Head: st.HeadSHA, Checks: names, Round: round, Rules: w.ci.rules, Why: why,
		Logs: sentLogs(st.Failed)})
	if m != nil {
		m.ci.rounds = round
	}
	return round, notes
}

// CIFixWaits begins why a ticket in review waits, while its CI fix round
// waits for another ticket or for room, as the inbox and status show it.
const CIFixWaits = "CI fix waits"

// mayFixCI is fixBlock's check for a CI fix round. A round that waits logs
// why once and records it on the ticket ("CI fix waits: every builder is
// busy"), so the inbox and status say it rather than the round waiting
// silently; one that may start clears it.
func (s *Scheduler) mayFixCI(ctx context.Context, l *loop, key string) bool {
	b, ok := s.fixBlock(ctx, l, key, turnCIFix)
	l.queueFix(fixFromCI, key, !ok && b.noBuilder)
	why := ""
	// A round that moved for plan usage has started on another machine,
	// so it waits for nothing.
	if !ok && !b.moved {
		l.awaiting[key] = b.why
		why = ciFixWhy(b)
	}
	if l.ciWaits[key] == why {
		return ok
	}
	if why == "" {
		delete(l.ciWaits, key)
	} else {
		l.ciWaits[key] = why
		s.log.Log(ctx, b.level, "CI fix waits", append([]any{"ticket", key, "holder", b.holder, "surface", b.surface, "reason", b.why}, b.attrs()...)...)
	}
	if err := s.d.Store.SetTicketWaits(context.WithoutCancel(ctx), s.cfg.RunID, key, why); err != nil {
		s.log.Warn("record why a CI fix round waits", "ticket", key, "err", err)
	}
	return ok
}

// ciFixWhy is a waiting CI fix round's reason as the ticket records it.
func ciFixWhy(b block) string {
	if b.holder != "" {
		return fmt.Sprintf("%s: %s holds %s", CIFixWaits, b.holder, b.surface)
	}
	return CIFixWaits + ": " + b.why
}

// Why a failed check got a rerun or a fix round, as CIActions reports it.
const (
	whyFlaky       = "its log names none of the files the branch changed, so it may be flaky"
	whyCancelled   = "its run was cancelled before it finished, and no newer run followed"
	whyReview      = "a review check: its verdict does not change on a rerun"
	whyVerdict     = "its review verdict on the pull request names a blocking finding, so a rerun gives the same"
	whyRerunFailed = "it failed again after a rerun"
	whyNotActions  = "not a GitHub Actions job, so it cannot be rerun"
	whyNamesAFile  = "its log, or that of a job that failed in its workflow run, names a file the branch changed"
	whyWithOthers  = "its log names none of the changed files, but another failure is real, so all are fixed at once"
)

// rerunnable are the failed checks worth a rerun before a fix round: an
// Actions job that is not a review, has no blocking verdict, not rerun on
// this head yet, whose log
// and the logs of the jobs that failed with it name none of the files the
// branch changed. Any other failure counts as real.
func rerunnable(ci ciState, st github.CIStatus, reviews []string) []github.FailedCheck {
	var out []github.FailedCheck
	for _, f := range st.Failed {
		if fixWhy(ci, st, f, reviews) == "" {
			out = append(out, f)
		}
	}
	return out
}

// fixWhy says why a failed check counts as real, or is empty when it is
// worth a rerun.
func fixWhy(ci ciState, st github.CIStatus, f github.FailedCheck, reviews []string) string {
	_, reran := ci.reran[f.Name]
	switch {
	case isCriterion(f):
		return whyCriterion
	case isReview(f.Name, reviews):
		return whyReview
	case ci.verdicts[f.Name] != "":
		return whyVerdict
	case reran:
		return whyRerunFailed
	case f.JobID == 0:
		return whyNotActions
	case namesAFile(allLogs(f), st.Changed):
		return whyNamesAFile
	}
	return ""
}

// reviewsToActOn is st cut down to its failed review checks, once every
// review check finished and one failed while other checks still run: a
// review's verdict is in its comment, so afm acts on it then rather than
// wait out the whole run. A cancelled review said nothing yet,
// so it waits for the run as before.
func reviewsToActOn(st github.CIStatus, reviews []string) (github.CIStatus, bool) {
	if len(st.Pending) == 0 || slices.ContainsFunc(st.Pending, func(name string) bool { return isReview(name, reviews) }) {
		return st, false
	}
	var failed []github.FailedCheck
	for _, f := range st.Failed {
		if f.Cancelled && isReview(f.Name, reviews) {
			return st, false
		}
		if isReview(f.Name, reviews) {
			failed = append(failed, f)
		}
	}
	if len(failed) == 0 {
		return st, false
	}
	st.Pending, st.Failed = nil, failed
	return st, true
}

// commentGrace is how long after a review finished afm still looks for
// the comment it writes, as GitHub's own reading of it allows a minute.
const commentGrace = 2 * time.Minute

// reviewsCommented reports whether every failed review left a comment
// while it ran, its verdict. One with none may have failed for GitHub or
// its runner, which only its log shows, and logs are read once the whole
// run finished: it waits for the run, so the infrastructure test sees its
// log. A review with no comment yet is asked again until
// commentGrace after it finished.
func (s *Scheduler) reviewsCommented(ctx context.Context, l *loop, key string, failed []github.FailedCheck) bool {
	w, all := l.waiting[key], true
	if w.ci.commented == nil {
		w.ci.commented = map[string]bool{}
	}
	for _, f := range failed {
		id := fmt.Sprintf("%s#%d", f.Name, f.JobID)
		found, read := w.ci.commented[id]
		if !read {
			_, err := s.lane(key).CI.ReviewComment(ctx, w.pr, f)
			found = err == nil
			if found || f.Completed.IsZero() || s.cfg.Clock().After(f.Completed.Add(commentGrace)) {
				w.ci.commented[id] = found
			}
		}
		all = all && found
	}
	l.waiting[key] = w
	return all
}

// isReview reports whether a check is one of the review checks.
func isReview(name string, reviews []string) bool {
	return github.CheckListed(name, reviews)
}

// allLogs is a failed check's log and those of the jobs that failed with it.
func allLogs(f github.FailedCheck) string {
	logs := []string{f.Log}
	for _, j := range f.Related {
		logs = append(logs, j.Log)
	}
	return strings.Join(logs, "\n")
}

// cancelledToRerun are the failed checks whose newest run was cancelled, an
// Actions job not rerun on this head yet. One cancelled again after its
// rerun counts as any other failure.
func cancelledToRerun(ci ciState, st github.CIStatus) []github.FailedCheck {
	var out []github.FailedCheck
	for _, f := range st.Failed {
		if _, reran := ci.reran[f.Name]; f.Cancelled && f.JobID != 0 && !reran {
			out = append(out, f)
		}
	}
	return out
}

// rerun starts the failed checks again, each for why, as rule decided. One
// that cannot be rerun is logged and tried again next poll.
func (s *Scheduler) rerun(ctx context.Context, l *loop, key string, checks []github.FailedCheck, reason, rule string) {
	w := l.waiting[key]
	if w.ci.reran == nil {
		w.ci.reran = map[string]int64{}
	}
	for _, f := range checks {
		if err := s.lane(key).CI.Rerun(ctx, f.JobID); err != nil {
			s.log.Warn("rerun a failed check", "ticket", key, "check", f.Name, "err", err)
			l.waiting[key] = w
			return
		}
		w.ci.reran[f.Name] = f.JobID
		if rule == RuleFlaky {
			if w.ci.flaky == nil {
				w.ci.flaky = map[string]int{}
			}
			w.ci.flaky[f.Name]++
		}
	}
	l.waiting[key] = w
	why := map[string]string{}
	for _, f := range checks {
		why[f.Name] = reason
	}
	s.ciSay(ctx, l, key, EventCIRerun, ciBody{Checks: checkNames(checks), Why: why, Rule: rule})
}

// fixCI resumes the builder with the failed checks, puts the fix through the
// review gate and pushes it. Anything that goes wrong stalls the ticket with
// its worktree kept, as a base update does; stopping afm interrupts it.
func (s *Scheduler) fixCI(ctx context.Context, w waitingPR, failed []github.FailedCheck, notes map[string]string, round int) result {
	prompt := func() string { return s.ciRoundPrompt(ctx, w.t.Key, w.pr, failed, w.ci.verdicts, notes, round) }
	if r, ok := s.onPinnedWorker(ctx, w, prompt, round); ok {
		return r
	}
	j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr, attempt: w.attempt, fixRound: fixCI}
	pr, err := j.ciFix(ctx, failed, w.ci.verdicts, notes, round)
	switch {
	case err == nil:
		return result{key: w.t.Key, t: w.t, sb: j.sb, pr: &pr, session: j.session, ciRounds: round, attempt: w.attempt}
	case ctx.Err() != nil:
		j.interrupt(ctx, err)
		return result{key: w.t.Key, sb: j.sb, err: err}
	}
	return j.stalledResult(ctx, err)
}

// ciRoundPrompt is what a CI fix round tells the builder: each failed
// check's log, and its review comment or verdict when it has one.
func (s *Scheduler) ciRoundPrompt(ctx context.Context, key string, pr int, failed []github.FailedCheck, verdicts, notes map[string]string,
	round int) string {
	failed = s.withReviewLogs(ctx, key, failed)
	// A check with a blocking verdict brings it as its note, as a review does.
	comments := s.reviewComments(ctx, key, pr, failed)
	for _, f := range failed {
		if c, ok := verdicts[f.Name]; ok {
			comments[f.Name] = c
		}
	}
	// What the check's author wrote since the head, read with afm's own
	// access, supersedes both: it holds them and anything posted later.
	maps.Copy(comments, s.checkPosts(ctx, key, pr, failed))
	return ciFixPrompt(pr, failed, comments, notes, round, s.ciRounds())
}

func (j *job) ciFix(ctx context.Context, failed []github.FailedCheck, verdicts, notes map[string]string, round int) (github.PR, error) {
	s := j.s
	names := list(checkNames(failed))
	j.saveState(ctx, StateBuilding, j.pr)
	// The worktree was torn down when the pull request opened.
	sb, err := j.lane().Sandboxes.Create(ctx, j.t.Key, j.t.Title)
	if sb.Dir != "" {
		j.sb = sb
	}
	if err != nil {
		return github.PR{}, fmt.Errorf("CI failed in %s; recreate the worktree: %w", names, err)
	}
	if j.session == "" {
		return github.PR{}, fmt.Errorf("CI failed in %s and there is no builder session to resume", names)
	}
	res, err := j.resumeAnswered(ctx, s.ciRoundPrompt(ctx, j.t.Key, j.pr, failed, verdicts, notes, round))
	switch {
	case unanswered(err):
		return github.PR{}, fmt.Errorf("CI fix round %d for %s: %w", round, names, err)
	case err != nil:
		return github.PR{}, fmt.Errorf("CI fix round %d for %s: builder failed: %w", round, names, err)
	case res.Report == nil:
		return github.PR{}, fmt.Errorf("CI fix round %d for %s: builder ended with no afm-report block", round, names)
	case res.Report.Status != "done":
		return github.PR{}, fmt.Errorf("CI fix round %d for %s: builder reported %s: %s", round, names, res.Report.Status, res.Report.Summary)
	}
	j.describeSections(ctx)
	if err := j.review(ctx); err != nil {
		return github.PR{}, fmt.Errorf("review after CI fix round %d: %w", round, err)
	}
	return j.publish(ctx, "")
}

// stallCI stalls a ticket whose CI is still red after its fix rounds. The
// worktree comes back on the branch so the recovery ref has something to
// keep; the pull request stays open for a person.
func (s *Scheduler) stallCI(ctx context.Context, w waitingPR, checks []string) result {
	j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr, attempt: w.attempt}
	cause := fmt.Errorf("CI still fails on pull request %d after %d fix rounds: %s", w.pr, w.ci.rounds, list(checks))
	sb, err := j.lane().Sandboxes.Create(ctx, j.t.Key, j.t.Title)
	if sb.Dir != "" {
		j.sb = sb
	}
	if err != nil {
		cause = fmt.Errorf("%w (recreating the worktree failed: %w)", cause, err)
	}
	st := j.stall(ctx, asHold(HoldCI, cause))
	s.ciEvent(ctx, w.t.Key, EventCIStalled, ciBody{PR: w.pr, Head: w.ci.head, Checks: checks, Round: w.ci.rounds, Kept: st.kept, Rules: w.ci.rules})
	return result{key: w.t.Key, sb: j.sb, err: cause, stall: st}
}

// reviewComments reads, for each failed review check, the comment its
// workflow wrote on the pull request: a review's findings are there, not in
// its log. One that cannot be read is said so in its place.
func (s *Scheduler) reviewComments(ctx context.Context, key string, pr int, failed []github.FailedCheck) map[string]string {
	out := map[string]string{}
	for _, f := range failed {
		if !isReview(f.Name, s.cfg.ReviewChecks) {
			continue
		}
		c, err := s.lane(key).CI.ReviewComment(ctx, pr, f)
		if err != nil {
			s.log.Warn("read a review check's comment", "pr", pr, "check", f.Name, "err", err)
			c = fmt.Sprintf("(the review's comment could not be read: %v)", err)
		}
		out[f.Name] = c
	}
	return out
}

// checkComments reads what a check's author wrote on a pull request since
// its head was made. *github.Client is one.
type checkComments interface {
	CheckComments(ctx context.Context, pr int, check github.FailedCheck) ([]string, error)
}

var _ checkComments = (*github.Client)(nil)

// checkPosts is, for each failed check whose author wrote on pull request
// pr since its head, what it wrote, joined: a check that posts its verdict
// as a comment or review keeps its findings there, not in its log, and a
// builder may not be allowed to read the pull request. A check
// with none, or whose posts cannot be read, has no entry, and the fix
// round falls back to the review comment and the log.
func (s *Scheduler) checkPosts(ctx context.Context, key string, pr int, failed []github.FailedCheck) map[string]string {
	out := map[string]string{}
	cc, ok := s.lane(key).CI.(checkComments)
	if !ok {
		return out
	}
	for _, f := range failed {
		posts, err := cc.CheckComments(ctx, pr, f)
		if err != nil {
			s.log.Warn("read what a failed check wrote on the pull request", "ticket", key, "pr", pr, "check", f.Name, "err", err)
			continue
		}
		if len(posts) > 0 {
			out[f.Name] = strings.Join(posts, "\n\n---\n\n")
		}
	}
	return out
}

// jobLogs reads an Actions job's log on demand. *github.Client is one.
type jobLogs interface {
	JobLog(ctx context.Context, jobID int64) string
}

var _ jobLogs = (*github.Client)(nil)

// withReviewLogs is failed with the log of each review job afm acted on
// before the rest of CI finished, which was not read then: its output may
// hold the findings, and is all the builder has when the review's comment
// cannot be read.
func (s *Scheduler) withReviewLogs(ctx context.Context, key string, failed []github.FailedCheck) []github.FailedCheck {
	jl, ok := s.lane(key).CI.(jobLogs)
	if !ok {
		return failed
	}
	out := slices.Clone(failed)
	for i, f := range out {
		if f.Log == "" && f.JobID != 0 && isReview(f.Name, s.cfg.ReviewChecks) {
			out[i].Log = jl.JobLog(ctx, f.JobID)
		}
	}
	return out
}

// ciFixPrompt tells the builder what failed: each check's log, and for a
// review check the comment holding its findings.
func ciFixPrompt(pr int, failed []github.FailedCheck, comments, notes map[string]string, round, rounds int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CI failed on your pull request %d (fix round %d of %d). The failed checks, each with its log's failed step "+
		"(the steps after it, such as uploads and cleanup, are left out):\n", pr, round, rounds)
	description := false
	for _, f := range failed {
		description = description || asksForDescription.MatchString(allLogs(f)) || asksForDescription.MatchString(comments[f.Name])
		log := f.Log
		switch {
		case log == "" && f.JobID == 0:
			log = "(no log: this check is not a GitHub Actions job)"
		case log == "":
			// A review acted on while other checks run: logs are read
			// only once the whole run finished.
			log = "(its log was not read: afm acted on the review before the rest of CI finished)"
		}
		fmt.Fprintf(&b, "\n### %s\n\n%s", f.Name, quoteLog(log, "this check's"))
		for _, j := range f.Related {
			fmt.Fprintf(&b, "\n#### %s (failed in the same workflow run as %s)\n\n%s", j.Name, f.Name, quoteLog(j.Log, "this job's"))
		}
		if c, ok := comments[f.Name]; ok {
			fmt.Fprintf(&b, "\nWhat this check wrote on the pull request, read by afm so you need not read the pull request yourself. "+
				"A review's verdict will not change until the work does:\n\n%s\n", c)
		}
		if n, ok := notes[f.Name]; ok {
			fmt.Fprintf(&b, "\nafm reran this check: %s. Find out why it fails with your branch, or show in your report that it fails on the base too.\n", n)
		}
	}
	if description {
		b.WriteString(prSectionHint)
	}
	if keptLogs(failed) {
		b.WriteString(ciLogHint)
	}
	b.WriteString("\nFind the cause and fix it, test-first where a test is missing, make sure the repo's checks pass here, " +
		"and commit. Never push, rebase or force push: afm pushes once the review gate passes. End with your afm-report block.")
	return b.String()
}

// quoteLog is a log as a fix prompt quotes it, or, for one afm could not
// read, a sentence saying so and why: the builder is told, not
// left to find out. whose names the log, such as "this check's".
func quoteLog(log, whose string) string {
	if why := github.UnreadWhy(log); why != "" {
		return fmt.Sprintf("afm could not read %s log, so it is not quoted here. gh said: %s\n", whose, why)
	}
	return fmt.Sprintf("```\n%s\n```\n", log)
}

func checkNames(failed []github.FailedCheck) []string {
	out := make([]string, len(failed))
	for i, f := range failed {
		out[i] = f.Name
	}
	return out
}

// pathToken is something in a log that looks like a file path.
var pathToken = regexp.MustCompile(`[A-Za-z0-9_./-]+\.[A-Za-z0-9]+`)

// namesAFile reports whether the log names one of the changed files, by its
// path, a longer path ending in it, or a shorter one it ends in: go test
// prints only a file's base name, a linter the absolute path on the runner.
func namesAFile(log string, changed []string) bool {
	for _, tok := range pathToken.FindAllString(log, -1) {
		tok = strings.TrimPrefix(tok, "./")
		for _, f := range changed {
			if tok == f || strings.HasSuffix(tok, "/"+f) || strings.HasSuffix(f, "/"+tok) {
				return true
			}
		}
	}
	return false
}
