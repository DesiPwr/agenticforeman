package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Reviews reads what people ask to change on a pull request, replies on it
// and asks them to review again. *github.Client is one.
type Reviews interface {
	ChangeRequest(ctx context.Context, pr int) (github.ChangeRequest, error)
	CommentOnPR(ctx context.Context, pr int, body string) error
	RerequestReview(ctx context.Context, pr int, reviewer string) error
}

// Events a person's requested changes write to the run's stream, each about
// a ticket. The body is a changesBody.
const (
	EventChangesRound = "changes_round" // the builder is making the changes a review asked for
	EventChangesHeld  = "changes_held"  // still asked for after the rounds, so held for a person
)

// ChangesEventKinds are every requested-changes event kind.
var ChangesEventKinds = []string{EventChangesRound, EventChangesHeld}

// DefaultChangeRounds is how many rounds of requested changes a ticket gets
// before it is held, as CI's fix rounds.
const DefaultChangeRounds = 2

// changesBody is a requested-changes event's body: the pull request, the
// round, the newest review acted on, who asked, and the open comments. A
// person sending the pull request back with afm rework has their note
// instead of a review.
type changesBody struct {
	PR        int             `json:"pr"`
	Round     int             `json:"round"`
	Review    int64           `json:"review"`
	Reviewers []string        `json:"reviewers"`
	Comments  []changeComment `json:"comments,omitempty"`
	Note      string          `json:"note,omitempty"`
}

type changeComment struct {
	Path   string `json:"path"`
	Line   int    `json:"line,omitempty"`
	Author string `json:"author,omitempty"`
	Body   string `json:"body"`
}

// changeState is what afm did about one ticket's requested changes in this
// run: the rounds spent, the reviews already acted on, and the last read's
// error, so each new one is logged once. It is kept by ticket, not with the
// open pull request, so a CI fix or base update in between keeps it.
type changeState struct {
	rounds  int
	handled map[int64]bool
	readErr string
}

func (s *Scheduler) changeRounds() int {
	if s.cfg.ChangeRounds > 0 {
		return s.cfg.ChangeRounds
	}
	return DefaultChangeRounds
}

func (l *loop) changeState(key string) *changeState {
	cs, ok := l.changes[key]
	if !ok {
		cs = &changeState{handled: map[int64]bool{}}
		l.changes[key] = cs
	}
	return cs
}

// checkChanges reads each open pull request's reviews once a poll. A
// changes-requested review afm has not acted on sends the ticket back to
// its builder, or, once the rounds are spent, holds it for a person. A
// review stands until its reviewer reviews again, so one already acted on
// waits for that. One conflicting with the base waits for its base update.
func (s *Scheduler) checkChanges(ctx context.Context, l *loop) {
	if !l.changesDue || l.stopErr != nil {
		return
	}
	l.changesDue = false
	for _, key := range slices.Sorted(maps.Keys(l.waiting)) {
		if len(l.waiting[key].conflicts) == 0 && s.lane(key).Reviews != nil {
			s.checkPRChanges(ctx, l, key)
			continue
		}
		// Its base update goes first; its fix round waits for that.
		l.unqueueFix(fixFromChanges, key)
	}
}

func (s *Scheduler) checkPRChanges(ctx context.Context, l *loop, key string) {
	w, cs := l.waiting[key], l.changeState(key)
	// A review fix round waits for a builder only while this read still
	// asks for one (mayFix); one whose reviews could not be read keeps
	// its place.
	queued := l.unqueueFix(fixFromChanges, key)
	cr, err := s.lane(key).Reviews.ChangeRequest(ctx, w.pr)
	if err != nil {
		l.queueFix(fixFromChanges, key, queued)
		if k := readErrKey(err); k != cs.readErr {
			s.log.Warn("read the pull request's reviews", "ticket", key, "pr", w.pr, "err", err)
			cs.readErr = k
		}
		return
	}
	cs.readErr = ""
	if !slices.ContainsFunc(cr.Reviews, func(r github.ChangeReview) bool { return !cs.handled[r.ID] }) {
		return
	}
	hold := cs.rounds >= s.changeRounds()
	// A round moved for plan usage takes what the reviewers asked to the
	// other machine's builder.
	l.turnNotes[key] = changesPrompt(w.pr, cr, cs.rounds+1, s.changeRounds())
	may := hold || s.mayFix(ctx, l, key)
	delete(l.turnNotes, key)
	if !may {
		// Moved, the round acts on these reviews there, so they count as
		// acted on.
		// Once its push lands, afm replies and asks for a re-review as
		// makeChanges does (collectMoved).
		if _, still := l.waiting[key]; !still && l.moved[key] != nil {
			for _, r := range cr.Reviews {
				cs.handled[r.ID] = true
			}
			cs.rounds++
			s.changesEvent(ctx, key, EventChangesRound, changesOf(w.pr, cs.rounds, cr))
			l.moved[key].changes, l.moved[key].round = &cr, cs.rounds
		}
		return
	}
	for _, r := range cr.Reviews {
		cs.handled[r.ID] = true
	}
	delete(l.waiting, key)
	delete(l.awaiting, key)
	l.inflight[key] = true
	if hold {
		s.changesEvent(ctx, key, EventChangesHeld, changesOf(w.pr, cs.rounds, cr))
		go func() { l.results <- s.holdChanges(ctx, w, cr, cs.rounds) }()
		return
	}
	cs.rounds++
	round := cs.rounds
	s.changesEvent(ctx, key, EventChangesRound, changesOf(w.pr, round, cr))
	rctx := l.stoppableRound(ctx, key)
	go func() { l.results <- s.makeChanges(rctx, w, cr, round) }()
}

func changesOf(pr, round int, cr github.ChangeRequest) changesBody {
	b := changesBody{PR: pr, Round: round, Reviewers: reviewers(cr)}
	for _, r := range cr.Reviews {
		b.Review = max(b.Review, r.ID)
	}
	for _, c := range cr.Comments {
		b.Comments = append(b.Comments, changeComment{Path: c.Path, Line: c.Line, Author: c.Author, Body: c.Body})
	}
	return b
}

func (s *Scheduler) changesEvent(ctx context.Context, key, kind string, b changesBody) {
	body, err := json.Marshal(b)
	if err == nil {
		_, err = s.d.Store.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: s.cfg.RunID, Kind: kind, Subject: key, Body: string(body)})
	}
	if err != nil {
		s.log.Warn("record requested changes", "ticket", key, "kind", kind, "err", err)
	}
	s.log.Info("changes requested", "ticket", key, "event", kind, "pr", b.PR, "round", b.Round, "reviewers", b.Reviewers)
}

// makeChanges resumes the builder with the review and its open comments,
// puts the result through the review gate, pushes it to the same pull
// request, then replies on it and asks the reviewers to review again.
// Anything that goes wrong stalls the ticket with its worktree kept;
// stopping afm interrupts it.
func (s *Scheduler) makeChanges(ctx context.Context, w waitingPR, cr github.ChangeRequest, round int) result {
	prompt := func() string { return changesPrompt(w.pr, cr, round, s.changeRounds()) }
	if r, ok := s.onPinnedWorker(ctx, w, prompt, w.ci.rounds); ok {
		if r.pr != nil {
			s.replyOnReview(ctx, w.t.Key, r.pr.Number, changesReply(cr, "", round, s.changeRounds()), reviewers(cr))
		}
		return r
	}
	j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr, attempt: w.attempt, fixRound: fixReview}
	pr, summary, err := j.redo(ctx, "changes were requested on pull request",
		fmt.Sprintf("making the requested changes (round %d)", round), changesPrompt(w.pr, cr, round, s.changeRounds()), nil)
	switch {
	case err == nil:
		s.replyOnReview(ctx, w.t.Key, pr.Number, changesReply(cr, summary, round, s.changeRounds()), reviewers(cr))
		j.comment(ctx, fmt.Sprintf("%s asked for changes on pull request %s. The builder made them (round %d of %d), "+
			"the review gate passed again, and afm asked for a re-review.", strings.Join(reviewers(cr), ", "), pr.URL, round, s.changeRounds()))
		return result{key: w.t.Key, t: w.t, sb: j.sb, pr: &pr, session: j.session, ciRounds: w.ci.rounds, attempt: w.attempt}
	case ctx.Err() != nil:
		j.interrupt(ctx, err)
		return result{key: w.t.Key, sb: j.sb, err: err}
	}
	return j.stalledResult(ctx, err)
}

// replyOnReview leaves body on the pull request and asks each reviewer to
// review again. Either failing is logged: the changes are pushed already.
func (s *Scheduler) replyOnReview(ctx context.Context, key string, pr int, body string, who []string) {
	ctx = context.WithoutCancel(ctx)
	reviews := s.lane(key).Reviews
	if reviews == nil {
		s.log.Warn("cannot comment on the pull request", "ticket", key, "pr", pr)
		return
	}
	if err := reviews.CommentOnPR(ctx, pr, body); err != nil {
		s.log.Warn("reply on the review", "ticket", key, "pr", pr, "err", err)
	}
	for _, r := range who {
		if err := reviews.RerequestReview(ctx, pr, r); err != nil {
			s.log.Warn("ask for a re-review", "ticket", key, "pr", pr, "reviewer", r, "err", err)
		}
	}
}

// holdChanges holds a ticket whose reviewers still ask for changes after
// its rounds, with the open comments, and says so on the pull request. The
// worktree comes back on the branch so the recovery ref has something to
// keep; the pull request stays open for a person.
func (s *Scheduler) holdChanges(ctx context.Context, w waitingPR, cr github.ChangeRequest, rounds int) result {
	who := strings.Join(reviewers(cr), ", ")
	cause := fmt.Errorf("%s still asks for changes on pull request %d after %d rounds of changes", who, w.pr, rounds)
	return s.holdAfterRounds(ctx, w, cause, openComments(cr.Comments), fmt.Sprintf("%s afm made %d rounds of changes on this pull request, the most it makes, "+
		"so a person takes it on from here.%s", mentions(cr), rounds, openComments(cr.Comments)))
}

// holdAfterRounds holds a ticket whose rounds of changes are spent, with
// detail after its cause, and leaves prBody on the pull request.
func (s *Scheduler) holdAfterRounds(ctx context.Context, w waitingPR, cause error, detail, prBody string) result {
	j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr, attempt: w.attempt}
	if err := j.reopen(ctx); err != nil {
		cause = fmt.Errorf("%w (recreating the worktree failed: %w)", cause, err)
	}
	ref, kept := j.keep(context.WithoutCancel(ctx))
	st := &stalled{t: j.t, sb: j.sb, pr: j.pr, attempt: j.attempts(), cause: asHold(HoldReview, cause), ref: ref, kept: kept, session: j.session}
	s.holdStall(ctx, st, EventStallHeld, cause.Error()+"."+detail)
	s.replyOnReview(ctx, w.t.Key, w.pr, prBody, nil)
	return result{key: w.t.Key, sb: j.sb, err: cause}
}

func reviewers(cr github.ChangeRequest) []string {
	out := make([]string, 0, len(cr.Reviews))
	for _, r := range cr.Reviews {
		if !slices.Contains(out, r.Author) {
			out = append(out, r.Author)
		}
	}
	return out
}

func mentions(cr github.ChangeRequest) string {
	who := reviewers(cr)
	for i, r := range who {
		who[i] = "@" + r
	}
	return strings.Join(who, " ")
}

// openComments lists the open review comments, each with its file and
// line, or is empty when there are none.
func openComments(cs []github.LineComment) string {
	if len(cs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nOpen review comments:\n")
	for _, c := range cs {
		fmt.Fprintf(&b, "\n- `%s` (%s): %s", where(c), c.Author, c.Body)
	}
	return b.String()
}

func where(c github.LineComment) string {
	if c.Line == 0 {
		return c.Path
	}
	return fmt.Sprintf("%s:%d", c.Path, c.Line)
}

// changesPrompt tells the builder what the reviewers asked: each review's
// summary and every open review comment, with its file and line.
func changesPrompt(pr int, cr github.ChangeRequest, round, rounds int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "A person reviewed your pull request %d and asked for changes (round %d of %d). Their review is your instruction.\n", pr, round, rounds)
	for _, r := range cr.Reviews {
		body := r.Body
		if body == "" {
			body = "(no summary; see the comments below)"
		}
		fmt.Fprintf(&b, "\n### Review by %s (%s)\n\n%s\n", r.Author, r.URL, body)
	}
	if len(cr.Comments) > 0 {
		b.WriteString("\n### Open review comments\n")
		for _, c := range cr.Comments {
			fmt.Fprintf(&b, "\n- `%s` (%s): %s\n", where(c), c.Author, c.Body)
		}
	}
	b.WriteString("\nMake each change, test-first where a test is missing, make sure the repo's checks pass here, and commit. " +
		"If you disagree with a comment, leave that code as it is and say why in your summary. " +
		"Never push, rebase or force push: afm pushes once the review gate passes. " +
		"End with your afm-report block; afm posts its summary on the pull request as what changed.")
	return b.String()
}

// changesReply is afm's reply on the pull request once the changes are
// pushed: what changed, the comments it was asked to address, and a request
// to review again.
func changesReply(cr github.ChangeRequest, summary string, round, rounds int) string {
	var b strings.Builder
	links := make([]string, 0, len(cr.Reviews))
	for _, r := range cr.Reviews {
		links = append(links, r.URL)
	}
	fmt.Fprintf(&b, "%s afm made the changes your review asked for (%s), round %d of %d. "+
		"The checks, QA and review passed again before the push.\n\n", mentions(cr), strings.Join(links, ", "), round, rounds)
	if summary = strings.TrimSpace(summary); summary != "" {
		fmt.Fprintf(&b, "What changed: %s\n\n", summary)
	}
	if len(cr.Comments) > 0 {
		b.WriteString("Review comments addressed:\n")
		for _, c := range cr.Comments {
			fmt.Fprintf(&b, "\n- `%s`: %s", where(c), c.Body)
		}
		b.WriteString("\n\n")
	}
	b.WriteString("Please review again.")
	return b.String()
}
