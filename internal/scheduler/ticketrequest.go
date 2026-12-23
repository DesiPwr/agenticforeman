package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// requestWait is a ticket whose review gate left it waiting on its
// builder's ticket request, which a person decides. It keeps its worktree,
// session and leases. resume, once set, is its builder's next instruction.
type requestWait struct {
	t       tracker.Ticket
	sb      sandbox.Sandbox
	session string
	pr      int
	attempt int
	waits   []int64
	resume  string
}

// requestWaitError ends a build whose only open findings are on criteria
// an open ticket request would move.
type requestWaitError struct{ outcome review.Outcome }

func (e *requestWaitError) Error() string { return e.outcome.Report() }

func (e *requestWaitError) decisions() []int64 {
	ids := make([]int64, len(e.outcome.Waiting))
	for i, w := range e.outcome.Waiting {
		ids[i] = w.Decision
	}
	return ids
}

// requested are key's criteria under a ticket request not yet applied,
// read as the gate asks: open, or answered while the ticket builds, which
// afm applies once the build ends. A store that cannot be read reports
// none, so the gate judges the ticket as it would without the request.
func (s *Scheduler) requested(ctx context.Context, key string) []review.Requested {
	if s.d.Decisions == nil {
		return nil
	}
	open, err := s.d.Decisions.RepoOpenPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the open ticket requests", "ticket", key, "err", err)
		return nil
	}
	answered, err := s.d.Decisions.RepoUnappliedPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the answered ticket requests", "ticket", key, "err", err)
		return nil
	}
	var out []review.Requested
	for _, d := range slices.Concat(open, answered) {
		if d.Asker != decision.AskerTicketRequest || !slices.Contains(d.Hold, key) {
			continue
		}
		r, err := decision.RequestOf(ctx, s.d.Decisions, d.ID)
		if err != nil {
			s.log.Warn("read a ticket request", "ticket", key, "decision", d.ID, "err", err)
			continue
		}
		if r.Criterion != "" {
			out = append(out, review.Requested{Decision: d.ID, Criterion: r.Criterion})
		}
	}
	return out
}

// waitOnRequest parks a ticket the gate left waiting on its ticket request:
// held, saying which decision it waits for, with its work kept for the
// resume. The run waits for the answer rather than ending.
func (s *Scheduler) waitOnRequest(ctx context.Context, l *loop, r result) {
	w := &requestWait{t: r.t, sb: r.sb, session: r.session, pr: r.waitPR, attempt: r.attempt, waits: r.requestWait}
	l.requestWaits[r.key] = w
	why := s.requestWaitText(ctx, w)
	s.save(ctx, store.Ticket{Key: r.key, State: StateHeld, Waits: why, Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
	s.comment(ctx, r.key, fmt.Sprintf("afm is not failing this ticket on the criterion its builder asked to move: %s\n\n%s", why, r.err))
	s.log.Info("waits on its ticket request", "ticket", r.key, "decisions", w.waits)
}

// applyRequests carries out each answered ticket request, in conductor
// code: applied in the tracker, rejected, or asked in the tracker. The
// ticket waiting on it then resumes, or is held for a person. The ticket a
// request files is filed before the answer is marked applied, so a failed
// filing is tried again at the next poll, by this start of the run or the
// next, and never lost; after that a step that fails is logged and the
// rest still run: the answer is applied once.
func (s *Scheduler) applyRequests(ctx context.Context, l *loop) {
	if s.d.Decisions == nil {
		return
	}
	ds, err := s.unappliedDecisions(ctx)
	if err != nil {
		s.log.Warn("list answered ticket requests", "err", err)
		return
	}
	for _, d := range ds {
		if d.Asker == decision.AskerTicketRequest {
			s.applyAnswered(ctx, l, d)
		}
	}
	s.launchRequestResumes(ctx, l)
}

// applyAnswered applies one answered ticket request, unless it waits for
// its ticket's build or its filing fails.
func (s *Scheduler) applyAnswered(ctx context.Context, l *loop, d store.PersonDecision) {
	r, err := decision.RequestOf(ctx, s.d.Decisions, d.ID)
	if err != nil {
		s.log.Warn("read an answered ticket request", "decision", d.ID, "err", err)
		return
	}
	// One filed before the ticket it moves to had a key names it by key now;
	// one whose ticket a pending request files waits for it.
	r = r.WithFiledKeys(ctx, s.d.Decisions)
	r, ready := s.movesReady(ctx, d, r)
	if !ready {
		return
	}
	// One that moves a criterion of a ticket still building is applied
	// once its build ends: parked on the request, or with its pull request
	// open. A new ticket changes nothing its requester builds.
	if r.Criterion != "" && l.inflight[r.Ticket] {
		return
	}
	filed, ok := s.changeTracker(ctx, l, d, r)
	if !ok {
		return
	}
	if err := s.d.Decisions.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
		s.log.Warn("mark the ticket request applied", "decision", d.ID, "err", err)
		return
	}
	s.applyRequest(ctx, l, d, r, filed)
}

// changeTracker makes an applied request's tracker changes: the ticket it
// files and the criterion it moves, quoted as the ticket has it. A
// criterion to move is checked before anything is filed or edited, unless
// an earlier try already moved it. It reports false when the request is not
// applied yet: its filing waits for the next poll, or a failure reopened
// it.
func (s *Scheduler) changeTracker(ctx context.Context, l *loop, d store.PersonDecision, r decision.Request) (string, bool) {
	if d.Answer != decision.RequestApply {
		return "", true
	}
	moves := r.Criterion != "" && !s.requestMoved(ctx, d.ID)
	byHand := false
	if moves {
		var err error
		if r, byHand, err = s.checkMovable(ctx, d, r); err != nil {
			s.failRequest(ctx, d, r, err)
			return "", false
		}
	}
	filed := ""
	if filesTicket(r) {
		var err error
		if filed, err = s.fileRequested(ctx, d, r); err != nil {
			s.filingFailed(ctx, l, d, r, err)
			return "", false
		}
		delete(l.filingFails, d.ID)
	}
	if moves && !s.moved(ctx, d, r, filed, byHand) {
		return "", false
	}
	return filed, true
}

// maxFilingTries is how many polls in a row a requested ticket's filing is
// tried before the request goes back to its person.
const maxFilingTries = 5

// filingFailed leaves a failed filing for the next poll, until it has
// failed maxFilingTries times: then the request is reported and open again.
func (s *Scheduler) filingFailed(ctx context.Context, l *loop, d store.PersonDecision, r decision.Request, err error) {
	// Stopped at the cap, which said so once: it waits quietly.
	if errors.Is(err, errFilingStopped) || ctx.Err() != nil {
		return
	}
	l.filingFails[d.ID]++
	if l.filingFails[d.ID] < maxFilingTries {
		s.log.Warn("file a requested ticket; the next poll tries again", "decision", d.ID, "ticket", r.Ticket, "err", err)
		return
	}
	delete(l.filingFails, d.ID)
	s.failRequest(ctx, d, r, err)
}

// moved moves the request's criterion, reporting false when it is not
// applied yet. An agent reading a note that could not run leaves the
// person's answer standing for the next poll; any other failure reopens it.
func (s *Scheduler) moved(ctx context.Context, d store.PersonDecision, r decision.Request, filed string, byHand bool) bool {
	err := s.moveCriterion(ctx, d, r, filed, byHand)
	if errors.Is(err, runtime.ErrAuth) || errors.Is(err, runtime.ErrUsageCap) {
		s.log.Warn("read a ticket request's note; the next poll tries again", "decision", d.ID, "err", err)
		return false
	}
	if err != nil {
		s.failRequest(ctx, d, r, err)
		return false
	}
	return true
}

// filesTicket reports whether applying the request files a ticket: a new
// one, or a criterion split off into one.
func filesTicket(r decision.Request) bool {
	return r.Criterion == "" || len(r.MoveTo) == 0
}

// requestNamed names the request's decision and its answer, as comments
// and prompts give it.
func requestNamed(d store.PersonDecision) string {
	return fmt.Sprintf("ticket request (decision %d, %s chose: %s)", d.ID, d.AnsweredBy, d.Options[d.Answer-1])
}

// applyRequest carries out the rest of the answer, its tracker changes
// made; filed is the ticket applying it filed, if any. Only a ticket the
// request held, one whose criterion it moves, resumes: a follow-up leaves
// its requester as it is.
func (s *Scheduler) applyRequest(ctx context.Context, l *loop, d store.PersonDecision, r decision.Request, filed string) {
	named := requestNamed(d)
	held := slices.Contains(d.Hold, r.Ticket)
	switch d.Answer {
	case decision.RequestApply:
		s.requestStep(ctx, d, r.Ticket, StepRequest, "Applied: "+r.What()+".", "")
		if held {
			who := "A person"
			if d.AnsweredBy == ArchitectBy {
				who = "afm's architect"
			}
			s.resumeOnRequest(ctx, l, r.Ticket, fmt.Sprintf("%s applied your %s. Your ticket's Acceptance criteria now read:\n\n%s",
				who, named, s.criteriaOf(ctx, r.Ticket)), d)
		}
		s.closeQuestion(ctx, d, r.Ticket, cmp.Or(filed, r.Ticket))
	case decision.RequestReject:
		s.requestStep(ctx, d, r.Ticket, StepRequest, "Rejected: "+r.What()+".", "")
		if !held {
			s.comment(ctx, r.Ticket, fmt.Sprintf("afm rejected this ticket's %s: no ticket is filed.", named))
			s.tellExistingTicket(ctx, d, r)
			s.closeQuestion(ctx, d, r.Ticket, "rejected, nothing filed")
			return
		}
		s.comment(ctx, r.Ticket, fmt.Sprintf("afm rejected this ticket's %s: it keeps the criterion %q.", named, r.Criterion))
		prompt := fmt.Sprintf("A person rejected your %s. Your ticket keeps the criterion %q: build it.", named, r.Criterion)
		if key := existingTicket(d, r); key != "" {
			prompt += " " + citeKey(d, key)
		}
		s.resumeOnRequest(ctx, l, r.Ticket, prompt, d)
		s.closeQuestion(ctx, d, r.Ticket, "rejected, "+r.Ticket+" keeps the criterion")
	default:
		for _, key := range d.Tickets {
			s.comment(ctx, key, fmt.Sprintf("%s's builder asks to %s. %s\n\nA person chose to ask here: the tickets' owner decides it in the tracker, and afm holds %s until then.",
				r.Ticket, r.What(), d.Reason, r.Ticket))
		}
		s.holdOnRequest(ctx, l, r.Ticket, "its ticket request was put to the tickets' owner in the tracker: "+r.What())
	}
}

// creator files tickets. Every tracker is one; the scheduler's Tracker
// need not be.
type creator interface {
	Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error)
	Link(ctx context.Context, from, to string, kind tracker.LinkKind) error
}

// fileRequested files the ticket the request asks for, as a follow-up of
// the asking ticket, blocking the tickets it names, and says so on the
// asking ticket. It is recorded as a step of applying d before anything
// else, so a later try returns it rather than filing it twice. A tracker
// that cannot file tickets leaves it to a person, with no key and no error.
func (s *Scheduler) fileRequested(ctx context.Context, d store.PersonDecision, r decision.Request) (string, error) {
	if key := s.requestFiled(ctx, d.ID); key != "" {
		return key, nil
	}
	named := requestNamed(d)
	c, ok := s.d.Tracker.(creator)
	if !ok {
		s.comment(ctx, r.Ticket, fmt.Sprintf("The tracker cannot file tickets, so a person must file %q for this ticket's %s.", r.Summary, named))
		return "", nil
	}
	nt := tracker.NewTicket{Team: s.cfg.Query.Team, Project: s.cfg.Query.Project, Title: r.Summary, Description: requestedDescription(r)}
	if r.Criterion != "" {
		// A split ticket sits where the ticket it comes off sits.
		nt.Parent = s.parentOf(ctx, r.Ticket)
	}
	if err := s.allowOne(ctx); err != nil {
		return "", fmt.Errorf("file %q: %w", r.Summary, err)
	}
	t, err := c.Create(ctx, nt)
	// A ticket made but reading back otherwise exists all the same: it is
	// kept, never filed again.
	if err != nil && (t.Key == "" || !errors.Is(err, tracker.ErrReadBack)) {
		return "", fmt.Errorf("file %q: %w", r.Summary, err)
	}
	s.filed(ctx, t.Key)
	if err != nil {
		s.log.Warn("a requested ticket reads back other than filed; it is kept", "ticket", t.Key, "err", err)
	}
	outside := s.addFiled(ctx, d, r, t.Key)
	var errs []error
	for _, b := range r.Blocks {
		// A split's link to its source is made once, when its criterion moves.
		if !splitsOff(r) || b != r.Ticket {
			errs = append(errs, c.Link(ctx, t.Key, b, tracker.LinkBlocks))
		}
	}
	// A split is linked to its source, as its order says, when its
	// criterion moves (splitLinkOf).
	if r.Ticket != "" && r.Criterion == "" && !slices.Contains(r.Blocks, r.Ticket) {
		errs = append(errs, c.Link(ctx, t.Key, r.Ticket, tracker.LinkRelates))
	}
	errs = append(errs, s.linkBlockers(ctx, c, r, t.Key), s.linkConsumers(ctx, c, d.ID, t.Key))
	if err := errors.Join(errs...); err != nil {
		s.log.Warn("link a requested ticket", "ticket", t.Key, "err", err)
	}
	s.comment(ctx, r.Ticket, fmt.Sprintf("afm filed %s, %q, as a follow-up of this ticket, for its %s.%s", t.Key, r.Summary, named, outside))
	return t.Key, nil
}

// addFiled records key, the ticket applying d filed, as the filing step.
// It joins the run as a ticket added by hand does, recorded
// before the filing step, which a later try reads as done. One for a repo
// the run does not hold stays out of it, in the ready state, and a step of
// d says which repo it needs: that sentence is returned, with a
// leading space, for the requester's comment; "" when it joins. A
// person's step never joins, and a step of d says so too.
func (s *Scheduler) addFiled(ctx context.Context, d store.PersonDecision, r decision.Request, key string) string {
	step, why := s.staysOut(r)
	if step == "" {
		s.appendEvent(ctx, store.Event{Kind: EventTicketAdded, Subject: key, Body: requestAdder + strconv.FormatInt(d.ID, 10)})
	}
	s.requestStep(ctx, d, r.Ticket, StepFiled, fmt.Sprintf("Filed %s, %q, as its follow-up.", key, r.Summary), key)
	if step == "" {
		return ""
	}
	outside := fmt.Sprintf("%s does not join this run: %s.", key, why)
	s.requestStep(ctx, d, r.Ticket, step, outside, key)
	s.log.Info("a requested ticket does not join the run", "ticket", key, "why", why)
	return " " + outside
}

// staysOut is the step saying r's ticket stays out of the run, and why: a
// person's step, or one for a repo the run does not hold
func (s *Scheduler) staysOut(r decision.Request) (string, string) {
	if r.PersonStep {
		return StepPersonStep, personStepWhy
	}
	if other, isOther := s.notHeld(requestRepo(r)); isOther {
		return StepOtherRepo, otherRepoWhy(other, s.cfg.Repos, s.cfg.Query.State)
	}
	return "", ""
}

// requestRepo is the repo r's ticket is built in: the one the request
// names, else its description's Repo: line; "" for none named.
func requestRepo(r decision.Request) string {
	return cmp.Or(strings.TrimSpace(r.Repo), plan.NamedRepo(r.Description))
}

// requestedDescription is the description of the ticket r files: its own
// words, one plain line naming where it came from, then one Acceptance
// criteria section holding the criteria the request states, so the ticket
// passes afm's own join check. The criteria come last, so the
// line does not read as one. The decision behind it stays in afm and on
// the requesting ticket: people reading the tracker see no afm internals
func requestedDescription(r decision.Request) string {
	desc := strings.TrimSpace(tracker.WithoutCriteria(r.Description) + "\n\n" + requestSource(r))
	// The repo it names goes on a Repo: line, as intake writes one, so
	// every run and plan reads where it is built.
	if repo := strings.TrimSpace(r.Repo); repo != "" && plan.NamedRepo(r.Description) == "" {
		desc = "Repo: " + repo + "\n\n" + desc
	}
	// A person's step says so first, so no run builds it.
	if r.PersonStep {
		desc = personStepLine + "\n\n" + desc
	}
	items := r.AllCriteria()
	if len(items) == 0 {
		return desc
	}
	return desc + "\n\n## Acceptance criteria\n\n* " + strings.Join(items, "\n* ")
}

// requestSource is the line naming where r's ticket came from: split off
// the requesting ticket, or a follow-up of it, and who raised it.
func requestSource(r decision.Request) string {
	from := "Follow-up of"
	if r.Criterion != "" {
		from = "Split from"
	}
	return fmt.Sprintf("%s %s, raised by %s.", from, r.Ticket, raisedBy(r.ProposedBy))
}

// raisedBy names who proposed a request in plain words. No one named, or
// anyone else, is the builder, which files every request.
func raisedBy(proposedBy string) string {
	p := strings.ToLower(proposedBy)
	switch {
	case strings.Contains(p, "qa"):
		return "QA"
	case strings.Contains(p, "architect"):
		return "the architect"
	case strings.Contains(p, "review"):
		return "the review"
	}
	return "the builder"
}

// requestFiled is the ticket applying decision id filed, "" when none was.
func (s *Scheduler) requestFiled(ctx context.Context, id int64) string {
	key, err := decision.FiledTicket(ctx, s.d.Decisions, id)
	if err != nil {
		s.log.Warn("read what applying a ticket request did", "decision", id, "err", err)
	}
	return key
}

// requestStep records a step of applying a ticket request on key.
func (s *Scheduler) requestStep(ctx context.Context, d store.PersonDecision, key, step, detail, filed string) {
	s.recordStep(ctx, appliedBody{Decision: d.ID, Ticket: key, By: d.AnsweredBy, Step: step, Detail: detail, Filed: filed})
}

// closeQuestion closes the request's question ticket once its answer is
// applied: the answer and what applying it did as a comment, the blocking
// link an older afm made from it unlinked, and the ticket moved to done.
// Each step that fails is logged and the rest still run.
func (s *Scheduler) closeQuestion(ctx context.Context, d store.PersonDecision, requester, applied string) {
	if d.TrackerKey == "" {
		return
	}
	text := fmt.Sprintf("%s %d, %s (%s chose it).\n\nApplied: %s", tracker.AnswerPrefix, d.Answer, d.Options[d.Answer-1], d.AnsweredBy, applied)
	s.comment(ctx, d.TrackerKey, text)
	s.unblockBy(ctx, d)
	if s.cfg.DoneState == "" {
		s.log.Warn("no done state, so the question ticket stays where it is", "question", d.TrackerKey)
		return
	}
	if err := s.moveTo(ctx, d.TrackerKey, s.cfg.DoneState); err != nil {
		s.log.Warn("move an applied ticket request's question to done", "question", d.TrackerKey, "err", err)
		return
	}
	s.requestStep(ctx, d, requester, StepQuestionClosed, fmt.Sprintf("Its question %s was answered and moved to %s.", d.TrackerKey, s.cfg.DoneState), "")
}

// unblockBy unlinks the request's question ticket from every ticket it
// blocks, as an older afm filed it, when the tracker can unlink.
func (s *Scheduler) unblockBy(ctx context.Context, d store.PersonDecision) {
	u, ok := s.d.Tracker.(tracker.Unlinker)
	if !ok {
		return
	}
	for _, key := range d.Tickets {
		if err := u.Unlink(ctx, d.TrackerKey, key, tracker.LinkBlocks); err != nil {
			s.log.Warn("unlink a ticket request's question from the ticket it blocks", "question", d.TrackerKey, "ticket", key, "err", err)
		}
	}
}

// sameCriterion reports whether two criteria are the same once case,
// punctuation and spacing are set aside.
func sameCriterion(a, b string) bool {
	return strings.Join(strings.FieldsFunc(strings.ToLower(a), notWord), " ") == strings.Join(strings.FieldsFunc(strings.ToLower(b), notWord), " ")
}

func notWord(r rune) bool {
	return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r <= 127
}

// criteriaOf is key's criteria as the tracker has them now.
func (s *Scheduler) criteriaOf(ctx context.Context, key string) string {
	if g, ok := s.d.Tracker.(ticketGetter); ok {
		if t, err := g.Get(ctx, key); err == nil {
			return tracker.Criteria(t.Description)
		}
	}
	return "(afm could not read them back; read the ticket)"
}

// resumeOnRequest gives the ticket waiting on the request its builder's
// next instruction. One no longer waiting in this run is resumed by a
// later run, in its own session when it has one.
func (s *Scheduler) resumeOnRequest(ctx context.Context, l *loop, key, prompt string, d store.PersonDecision) {
	prompt += "\n\nQA and review judge your ticket against these criteria now. Make sure the repo's checks pass, commit, and end with your afm-report block. " +
		"Never push, rebase or force push."
	if d.Note != "" {
		prompt = strings.Replace(prompt, "\n\n", fmt.Sprintf("\n\nTheir note: %s\n\n", d.Note), 1)
	}
	if w, ok := l.requestWaits[key]; ok {
		w.waits = slices.DeleteFunc(w.waits, func(id int64) bool { return id == d.ID })
		w.resume = strings.TrimSpace(w.resume + "\n\n" + prompt)
		// It no longer shows as waiting for the decision just applied
		s.save(ctx, store.Ticket{Key: key, State: StateHeld, Waits: s.requestWaitText(ctx, w), Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
		return
	}
	if s.atWork(l, key) {
		return
	}
	err := s.resumeByDecision(ctx, key, store.Resume{TicketKey: key, By: d.AnsweredBy, Note: prompt,
		Reason: fmt.Sprintf(reasonTicketRequest+"%d", d.ID), Session: s.builderSession(ctx, key, d.RunID)})
	if err != nil {
		s.log.Warn("resume a ticket after its ticket request", "ticket", key, "err", err)
	}
}

// requestWaitText is why a ticket parked on its ticket requests waits: the
// first decision it still waits on, or, all decided, a free builder.
func (s *Scheduler) requestWaitText(ctx context.Context, w *requestWait) string {
	if len(w.waits) == 0 {
		return "its ticket requests are applied; it resumes once a builder is free"
	}
	if d, err := s.d.Decisions.PersonDecisionByID(ctx, w.waits[0]); err == nil {
		return decision.Waits(d)
	}
	return "waits for a person to decide its ticket request"
}

// holdOnRequest holds the ticket waiting on the request for a person, with
// its work kept.
func (s *Scheduler) holdOnRequest(ctx context.Context, l *loop, key, why string) {
	w, ok := l.requestWaits[key]
	if !ok {
		return
	}
	delete(l.requestWaits, key)
	s.endRequestWait(ctx, key, w, StateHeld, why)
}

// endRequestWait leaves a waiting ticket in state, keeping its work under a
// recovery ref and releasing its leases.
func (s *Scheduler) endRequestWait(ctx context.Context, key string, w *requestWait, state, why string) {
	ctx = context.WithoutCancel(ctx)
	j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr, attempt: w.attempt}
	_, kept := j.keep(ctx)
	s.save(ctx, store.Ticket{Key: key, State: state, Waits: why, Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
	s.comment(ctx, key, fmt.Sprintf("afm is holding this ticket for a person: %s\n\nWork is kept: %s.", why, kept))
	s.endLeases(ctx, key)
	s.log.Info("held after its ticket request", "ticket", key, "reason", why)
}

// launchRequestResumes resumes each waiting ticket whose requests are all
// decided, in its own session on its updated criteria, while builders are
// free.
func (s *Scheduler) launchRequestResumes(ctx context.Context, l *loop) {
	for _, key := range slices.Sorted(maps.Keys(l.requestWaits)) {
		w := l.requestWaits[key]
		if w.resume == "" || len(w.waits) > 0 || l.stopErr != nil || s.conductorFull(l) {
			continue
		}
		if _, busy := s.builderBusy(ctx, l, key); busy {
			continue
		}
		delete(l.requestWaits, key)
		l.inflight[key] = true
		if g, ok := s.d.Tracker.(ticketGetter); ok {
			if t, err := g.Get(ctx, key); err == nil {
				w.t.Description = t.Description
			}
		}
		go func() {
			j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr, attempt: w.attempt}
			pr, err := j.carryOn(ctx, w.resume)
			l.results <- j.result(ctx, pr, err)
		}()
	}
}

// endRequestWaits holds the tickets still waiting on a request when the
// run ends. The decision stays open; once it is answered, a later run
// applies it and resumes the ticket.
func (s *Scheduler) endRequestWaits(ctx context.Context, l *loop, why string) {
	for _, key := range slices.Sorted(maps.Keys(l.requestWaits)) {
		w := l.requestWaits[key]
		delete(l.requestWaits, key)
		s.endRequestWait(ctx, key, w, StateHeld, "the run ended while it waited on its ticket request ("+why+")")
	}
}
