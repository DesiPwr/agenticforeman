package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// EventQABounced is written to the run a ticket was done in when a tester
// sends it back. Its body is a qaBounced.
const EventQABounced = "qa_bounced"

// mergedPrefix starts the comment afm leaves as it moves a ticket to done,
// so the comments after the last one are those since then.
const mergedPrefix = "Merged: "

// bounceTracker is what a QA bounce needs of the tracker: tickets'
// statuses, read many at once, a ticket's comments, the move back to
// ready and a comment. A tracker that cannot read comments cannot bounce.
type bounceTracker interface {
	ticketMover
	readyLister
	tracker.CommentLister
}

// bouncer is t as a bounceTracker, or errNoComments when it cannot read
// comments.
func bouncer(t orgTracker, err error) (bounceTracker, error) {
	if err != nil {
		return nil, err
	}
	bt, ok := t.(bounceTracker)
	if !ok {
		return nil, errNoComments
	}
	return bt, nil
}

// qaBounced is a tester sending a done ticket back: the comments they left
// since afm moved it to done, oldest first.
type qaBounced struct {
	By       string          `json:"by"`
	Status   string          `json:"status"`
	PR       int             `json:"pr"`
	Round    int             `json:"round"`
	Session  string          `json:"session,omitempty"`
	Comments []bounceComment `json:"comments"`
	// ToRun is the run that builds it again, 0 when none does yet; Waits
	// then says why.
	ToRun int64  `json:"to_run,omitempty"`
	Waits string `json:"waits,omitempty"`
}

type bounceComment struct {
	Author string `json:"author,omitempty"`
	Body   string `json:"body"`
}

// done is a ticket afm built and merged, in the newest run that has it.
type done struct {
	run    store.Run
	ticket store.Ticket
}

// noticeBounces puts back in the queue every done ticket a tester moved to
// the pack's QA failed status, with their comments for its builder, and
// has it built again (see bounceTo). A done ticket moved to the ready
// status is the same bounce, as a tester may move it there by mistake,
// unless afm itself sent it back from that run. The
// done tickets not yet bounced from their run are read in one batched read
// a sweep, not one call each. A pack that names no such status turns it
// off.
func (b *backend) noticeBounces(ctx context.Context) error {
	status := b.cfg.Pack.Statuses.QAFailed
	if status == "" {
		return nil
	}
	due, err := b.bounceable(ctx)
	if err != nil || len(due) == 0 {
		return err
	}
	tr, err := b.cfg.Bounces()
	if err != nil {
		return fmt.Errorf("open the tracker to look for QA bounces: %w", err)
	}
	keys := make([]string, len(due))
	for i, d := range due {
		keys[i] = d.ticket.Key
	}
	statuses, err := b.trackerStatuses(ctx, tr, keys)
	if err != nil {
		return fmt.Errorf("look for QA bounces: %w", err)
	}
	var errs []error
	for _, d := range due {
		got := statuses[d.ticket.Key]
		if !strings.EqualFold(got, status) && (d.sentBack || !strings.EqualFold(got, b.cfg.Pack.Statuses.Ready)) {
			continue
		}
		if err := b.bounce(ctx, tr, d.done, got, d.round); err != nil {
			errs = append(errs, fmt.Errorf("%s in run %d: %w", d.ticket.Key, d.run.ID, err))
		}
	}
	return errors.Join(errs...)
}

// dueBounce is a done ticket a tester could send back, the round its
// bounce would be, and whether afm sent it back from its run another way,
// as when a requirement it carries changed.
type dueBounce struct {
	done
	round    int
	sentBack bool
}

// bounceable is every ticket done in its newest run, in a repo, and not
// bounced from that run yet.
func (b *backend) bounceable(ctx context.Context) ([]dueBounce, error) {
	newest, err := b.newestTickets(ctx)
	if err != nil {
		return nil, err
	}
	var due []dueBounce
	for _, d := range newest {
		if ticketRepo(d.run, d.ticket) == "" || d.ticket.State != scheduler.StateDone {
			continue
		}
		round, sentBack, ok, err := b.nextRound(ctx, d)
		if err != nil {
			return nil, err
		}
		if ok {
			due = append(due, dueBounce{done: d, round: round, sentBack: sentBack})
		}
	}
	return due, nil
}

// newestTickets is each ticket key with the newest run that has it, in key
// order.
func (b *backend) newestTickets(ctx context.Context) ([]done, error) {
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	byKey := map[string]done{}
	for _, r := range runs {
		tickets, err := b.st.ListTickets(ctx, r.ID)
		if err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		for _, t := range tickets {
			if cur, ok := byKey[t.Key]; !ok || r.ID > cur.run.ID {
				byKey[t.Key] = done{run: r, ticket: t}
			}
		}
	}
	out := make([]done, 0, len(byKey))
	for _, d := range byKey {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b done) int { return strings.Compare(a.ticket.Key, b.ticket.Key) })
	return out, nil
}

// nextRound is the round the ticket's next bounce would be, whether afm
// sent it back from this run another way (a resume no run took yet, as a
// changed requirement leaves), and false when it was already bounced from
// this run.
func (b *backend) nextRound(ctx context.Context, d done) (int, bool, bool, error) {
	rs, err := b.st.ListResumes(ctx, d.ticket.Key)
	if err != nil {
		return 0, false, false, err //nolint:wrapcheck // store errors say what failed
	}
	round, sentBack := 1, false
	for _, r := range rs {
		if r.Round == 0 {
			// Only one no run took yet: a person's resume taken before the
			// ticket merged is history, not afm sending it back now.
			sentBack = sentBack || (r.RunID == d.run.ID && r.TakenBy == 0)
			continue
		}
		if r.RunID == d.run.ID {
			return 0, false, false, nil
		}
		round = max(round, r.Round+1)
	}
	return round, sentBack, true, nil
}

// bounce sends the ticket, which the tracker has in the QA failed status
// status, back to its builder, and has a run build it again. The tracker
// is moved first, so a failed move leaves the ticket for the next sweep.
func (b *backend) bounce(ctx context.Context, tr bounceTracker, d done, status string, round int) error {
	key := d.ticket.Key
	all, err := tr.Comments(ctx, key)
	if err != nil {
		return fmt.Errorf("read its comments: %w", err)
	}
	said := sinceMerged(all)
	session, err := b.builderSession(ctx, d.run.ID, key)
	if err != nil {
		return err
	}
	ready := b.cfg.Pack.Statuses.Ready
	if err := tr.MoveTo(ctx, key, ready); err != nil {
		return fmt.Errorf("move it to %s: %w", ready, err)
	}
	ev := qaBounced{By: bouncedBy(said), Status: status, PR: d.ticket.PR, Round: round, Session: session, Comments: said}
	if _, err := b.st.RequestResume(ctx, store.Resume{RunID: d.run.ID, TicketKey: key, By: ev.By, Note: bounceNote(said),
		Reason: "a tester moved it to " + status, Session: session, Round: round, PR: d.ticket.PR}); err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	ev.ToRun, ev.Waits = b.bounceTo(ctx, d, ev.By)
	if err := tr.Comment(ctx, key, pickedUp(status, len(said), ev.ToRun)); err != nil {
		b.cfg.Log.Warn("comment on the bounced ticket", "ticket", key, "err", err)
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("record the bounce: %w", err)
	}
	b.cfg.Log.Info("QA sent a ticket back", "run", d.run.ID, "ticket", key, "round", round, "comments", len(said), "to_run", ev.ToRun)
	return b.event(ctx, d.run.ID, EventQABounced, key, string(body))
}

// bounceTo has a run build the bounced ticket again, once its bounce is
// kept, and returns that run, or 0 and why none does yet. Its
// run, while it runs, lists it again, as after a person's resume; a run
// that stopped or finished is followed by a run of the ticket alone on its
// approved plan, as afm resume starts one (see rerunOf). Without either,
// the bounce waits for the next run of its repo, which takes it.
func (b *backend) bounceTo(ctx context.Context, d done, by string) (int64, string) {
	key := d.ticket.Key
	switch d.run.State {
	case store.RunRunning:
		t := d.ticket
		t.State, t.Waits = scheduler.StateResumed, scheduler.WaitResumeApplied
		if err := b.st.SaveTicket(ctx, t); err != nil {
			b.cfg.Log.Error("mark a bounced ticket resumed in its running run", "ticket", key, "run", d.run.ID, "err", err)
			return 0, fmt.Sprintf("afm could not put it back in run %d: %v", d.run.ID, err)
		}
		return d.run.ID, ""
	case store.RunStopped, store.RunFinished:
	default:
		return 0, fmt.Sprintf("run %d is %s", d.run.ID, d.run.State)
	}
	p, err := b.approvedPlan(ctx, d.run.ID)
	if err != nil {
		return 0, fmt.Sprintf("afm could not read run %d's plan: %v", d.run.ID, err)
	}
	to, err := b.rerunOf(ctx, d.run, key, p, api.ResumeOptions{By: by})
	if err != nil {
		return 0, err.Error()
	}
	if !to.ok {
		return 0, to.why
	}
	id, err := b.rerun(ctx, d.run, key, to, by)
	if err != nil {
		b.cfg.Log.Error("start a run of a bounced ticket", "ticket", key, "run", d.run.ID, "err", err)
		return 0, "afm could not start a run of it: " + err.Error()
	}
	return id, ""
}

// sinceMerged are the comments after afm's last merge comment, which it
// leaves as it moves a ticket to done. With none, no comment is known to be
// newer, so none is taken.
func sinceMerged(all []tracker.Comment) []bounceComment {
	start := -1
	for i, c := range all {
		if strings.HasPrefix(c.Body, mergedPrefix) {
			start = i + 1
		}
	}
	out := []bounceComment{}
	if start < 0 {
		return out
	}
	for _, c := range all[start:] {
		if body := strings.TrimSpace(c.Body); body != "" {
			out = append(out, bounceComment{Author: c.Author, Body: body})
		}
	}
	return out
}

// bouncedBy names who sent the ticket back: the comments' authors, or QA
// when none is known.
func bouncedBy(said []bounceComment) string {
	var names []string
	for _, c := range said {
		if c.Author != "" && !slices.Contains(names, c.Author) {
			names = append(names, c.Author)
		}
	}
	if len(names) == 0 {
		return "QA"
	}
	return strings.Join(names, ", ")
}

// bounceNote is the tester's comments as the builder's instruction, empty
// when there are none.
func bounceNote(said []bounceComment) string {
	parts := make([]string, 0, len(said))
	for _, c := range said {
		if c.Author == "" {
			parts = append(parts, c.Body)
			continue
		}
		parts = append(parts, c.Author+": "+c.Body)
	}
	return strings.Join(parts, "\n\n")
}

func pickedUp(status string, comments int, toRun int64) string {
	what := "with no comments, so its builder checks every criterion again"
	switch comments {
	case 0:
	case 1:
		what = "with the tester's comment as its builder's instruction"
	default:
		what = fmt.Sprintf("with the tester's %d comments as its builder's instruction", comments)
	}
	who := "The next afm run"
	if toRun != 0 {
		who = fmt.Sprintf("afm run %d", toRun)
	}
	return fmt.Sprintf("This ticket moved to %s; afm picked it up. %s builds it again, %s, on a new branch and pull request.", status, who, what)
}
