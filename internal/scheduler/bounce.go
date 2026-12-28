package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// createSandbox makes the ticket's worktree: for a ticket QA sent back, on
// a new branch from the base, since its old branch merged; else as always.
// The bounce is the one a stalled build carried, or else pending.
func (j *job) createSandbox(ctx context.Context, pending *store.Resume) (sandbox.Sandbox, error) {
	b := j.resumed
	if b == nil {
		b = pending
	}
	if b != nil && b.Round > 0 {
		return j.lane().Sandboxes.CreateFresh(ctx, j.t.Key, j.t.Title, fmt.Sprintf("-qa%d", b.Round)) //nolint:wrapcheck // run wraps
	}
	if c := j.carried; c != nil && c.branch != "" {
		return j.lane().Sandboxes.CreateOn(ctx, j.t.Key, c.branch) //nolint:wrapcheck // as above
	}
	return j.lane().Sandboxes.Create(ctx, j.t.Key, j.t.Title) //nolint:wrapcheck // as above
}

// pendingResume is the newest resume of the ticket no run has taken, filed
// in a run where the ticket was in the repo it is in here, without taking
// it; nil when there is none or the build already has one. This matches as
// store.TakeResume does. A retry looks only for a bounce, which a first
// build whose worktree failed left untaken. A store that cannot be read
// builds the ticket as if there were none.
func (j *job) pendingResume(ctx context.Context) *store.Resume {
	if j.resumed != nil {
		return nil
	}
	rs, err := j.s.d.Store.ListResumes(ctx, j.t.Key)
	if err != nil || len(rs) == 0 {
		j.warnResume(err)
		return nil
	}
	cur, err := j.ticketRepo(ctx, j.s.cfg.RunID, j.s.repoOf(j.t.Key))
	if err != nil {
		j.warnResume(err)
		return nil
	}
	for i := len(rs) - 1; i >= 0; i-- {
		r := rs[i]
		if r.TakenBy != 0 || (j.prev != nil && r.Round == 0) {
			continue
		}
		from, err := j.ticketRepo(ctx, r.RunID, "")
		if err != nil {
			j.warnResume(err)
			return nil
		}
		if from == cur {
			return &r
		}
	}
	return nil
}

// ticketRepo is the job's ticket's repo in a run: its saved row's, else
// planned, else the run's repo.
func (j *job) ticketRepo(ctx context.Context, runID int64, planned string) (string, error) {
	t, err := j.s.d.Store.GetTicket(ctx, runID, j.t.Key)
	switch {
	case err == nil && t.Repo != "":
		return t.Repo, nil
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return "", fmt.Errorf("read %s in run %d: %w", j.t.Key, runID, err)
	case planned != "":
		return planned, nil
	}
	run, err := j.s.d.Store.GetRun(ctx, runID)
	if err != nil {
		return "", fmt.Errorf("read run %d: %w", runID, err)
	}
	return run.Repo, nil
}

func (j *job) warnResume(err error) {
	if err != nil {
		j.s.log.Warn("read the resume requests", "ticket", j.t.Key, "err", err)
	}
}

// bounced reports whether the build takes a tester's QA bounce.
func (j *job) bounced() bool { return j.resumed != nil && j.resumed.Round > 0 }

// follows is the merged pull request QA sent the ticket back from, which
// its new pull request links to; 0 for any other build.
func (j *job) follows() int {
	if !j.bounced() {
		return 0
	}
	return j.resumed.PR
}

// bounceTurn is the first turn of a ticket QA sent back: its builder's
// session goes on with the tester's comments when there is one and the
// runtime still has it, else a new builder starts from the merged code
// with them in its brief.
func (j *job) bounceTurn(ctx context.Context, req runtime.Request, b resumeBody) (runtime.Result, error) {
	r := *j.resumed
	if j.prev != nil {
		// A stall's retry gets a new builder, told what QA found; the first
		// build already recorded taking the bounce.
		req.Brief += bounceBrief(r)
		return j.s.d.Builder.Start(ctx, req) //nolint:wrapcheck // buildTurns wraps
	}
	if r.Session != "" {
		j.session = r.Session
		res, err := j.resume(ctx, bouncePrompt(r))
		if err == nil || !startInstead(ctx, err) {
			b.Session = r.Session
			j.resumedEvent(ctx, b)
			// Recorded in this run too, so its page lists the session it resumed.
			if err := j.s.d.Store.SaveSession(ctx, store.Session{ID: r.Session, RunID: j.s.cfg.RunID, TicketKey: j.t.Key,
				Role: "builder", Runtime: j.s.cfg.Runtime}); err != nil {
				j.s.log.Warn("record session", "ticket", j.t.Key, "err", err)
			}
			return res, err
		}
		j.s.log.Warn("resume the builder QA sent back; starting a new one", "ticket", j.t.Key, "session", r.Session, "err", err)
		j.session = ""
	}
	j.resumedEvent(ctx, b)
	req.Brief += bounceBrief(r)
	return j.s.d.Builder.Start(ctx, req) //nolint:wrapcheck // buildTurns wraps
}

// startInstead reports whether a failed resume of a bounced builder should
// give way to a new builder: anything but a cancel, an auth failure, the
// usage cap, the time cap or an unhandled blocking message, which a new
// builder would meet as well, or which means the session did work.
func startInstead(ctx context.Context, err error) bool {
	return ctx.Err() == nil && !errors.Is(err, runtime.ErrAuth) && !errors.Is(err, runtime.ErrUsageCap) &&
		!errors.Is(err, runtime.ErrTimeCap) && !errors.Is(err, runtime.ErrBlockingUnhandled)
}

// testerSaid is the tester's comments as an instruction, or what to do
// when they left none.
func testerSaid(r store.Resume) string {
	if r.Note == "" {
		return "The tester left no comments. Check every acceptance criterion against the merged code, find what fails, and fix it."
	}
	return "The earlier merged change did not satisfy the tester. Their comments, which are your instruction:\n" + r.Note
}

// bouncePrompt is the bounced builder's first prompt when its session goes
// on.
func bouncePrompt(r store.Resume) string {
	return fmt.Sprintf(`QA sent this ticket back after %s merged (%s, round %d).
%s
This worktree is a new branch from the base, which already has your merged work. Fix what QA found, commit, and end with your afm-report block.`,
		mergedWork(r.PR), cmp.Or(r.Reason, "QA failed"), r.Round, testerSaid(r))
}

// mergedWork names what QA sent back: the merged pull request, or its
// earlier work for a ticket merged outside afm, which knows of no pull
// request.
func mergedWork(pr int) string {
	if pr == 0 {
		return "its earlier work"
	}
	return fmt.Sprintf("pull request #%d", pr)
}

// bounceBrief tells a new builder of a bounced ticket what QA sent back.
func bounceBrief(r store.Resume) string {
	return fmt.Sprintf(`
QA sent this ticket back after %s merged (%s, round %d), and you take it over.
%s
This worktree is a new branch from the base, which already has the merged work; read it first, then fix what QA found.
`, mergedWork(r.PR), cmp.Or(r.Reason, "QA failed"), r.Round, testerSaid(r))
}
