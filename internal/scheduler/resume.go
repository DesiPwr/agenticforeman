package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventResumed is written when a build takes a person's request to resume
// a held ticket. Its body is a resumeBody; Session is empty when a new
// builder started rather than the held one's session.
const EventResumed = "resumed"

type resumeBody struct {
	By      string `json:"by"`
	Note    string `json:"note,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Waits   string `json:"waits,omitempty"`
	Session string `json:"session,omitempty"`
	Ref     string `json:"ref,omitempty"`
	FromRun int64  `json:"from_run"`
	// Round and PR are set when QA sent the ticket back: which bounce it
	// is and the merged pull request sent back.
	Round int `json:"round,omitempty"`
	PR    int `json:"pr,omitempty"`
}

// takeResume takes a person's request to resume the ticket, if there is
// one. A store that cannot be read builds the ticket as if there were none,
// since a build without the note is still a build.
func (j *job) takeResume(ctx context.Context) {
	r, err := j.s.d.Store.TakeResume(ctx, j.s.cfg.RunID, j.t.Key)
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		j.s.log.Warn("read the resume request", "ticket", j.t.Key, "err", err)
		return
	}
	j.resumed = &r
}

// sameSession reports whether the resumed ticket's builder session can go
// on: it has one, and its worktree is still where that session left it.
func (j *job) sameSession() bool {
	return j.resumed != nil && j.resumed.Session != "" && j.sb.Kept
}

// firstTurn starts the ticket's builder, or for a resumed ticket whose
// session can go on, resumes that session with the note as its prompt.
func (j *job) firstTurn(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	if j.resumed == nil && j.carried != nil {
		return j.carriedTurn(ctx, req)
	}
	if j.resumed == nil {
		return j.s.d.Builder.Start(ctx, req) //nolint:wrapcheck // buildTurns wraps
	}
	b := resumeBody{By: j.resumed.By, Note: j.resumed.Note, Reason: j.resumed.Reason, Waits: j.resumed.Waits,
		Ref: j.resumed.Ref, FromRun: j.resumed.RunID, Round: j.resumed.Round, PR: j.resumed.PR}
	if j.resumed.Round > 0 {
		return j.bounceTurn(ctx, req, b)
	}
	if !j.sameSession() {
		j.resumedEvent(ctx, b)
		req.Brief += resumeBrief(*j.resumed, j.sb.Kept)
		return j.s.d.Builder.Start(ctx, req) //nolint:wrapcheck // as above
	}
	b.Session = j.resumed.Session
	j.resumedEvent(ctx, b)
	j.session = j.resumed.Session
	// Recorded in this run too, so its page lists the session it resumed.
	if err := j.s.d.Store.SaveSession(ctx, store.Session{ID: j.session, RunID: j.s.cfg.RunID, TicketKey: j.t.Key,
		Role: "builder", Runtime: j.s.cfg.Runtime}); err != nil {
		j.s.log.Warn("record session", "ticket", j.t.Key, "err", err)
	}
	return j.resume(ctx, resumePrompt(*j.resumed)+j.notes())
}

func (j *job) resumedEvent(ctx context.Context, b resumeBody) {
	body, err := json.Marshal(b)
	if err != nil {
		j.s.log.Warn("encode resume", "ticket", j.t.Key, "err", err)
		return
	}
	j.s.appendEvent(ctx, store.Event{Kind: EventResumed, Subject: j.t.Key, Body: string(body)})
}

// resumePrompt is the held builder's first prompt when its session goes on.
func resumePrompt(r store.Resume) string {
	return fmt.Sprintf(`%s resumed this ticket after afm held it.
Why afm held it: %s
Their note for you: %s
Your work is in this worktree as you left it. Read the note, fix what stopped you, finish the ticket, commit, and end with your afm-report block.`,
		r.By, cmp.Or(r.Reason, "(no reason was recorded)"), cmp.Or(r.Note, "(no note)"))
}

// resumeBrief tells a new builder of a resumed ticket why it was held, the
// person's note, and where the earlier work is.
func resumeBrief(r store.Resume, kept bool) string {
	work := "No recovery ref was kept, so start from what this worktree holds."
	switch {
	case r.Ref != "" && kept:
		work = fmt.Sprintf("The earlier work is in this worktree as it was left; the recovery ref %s holds the same.", r.Ref)
	case r.Ref != "":
		work = fmt.Sprintf("This worktree was made again, so first restore the earlier work from the recovery ref %s with `git checkout %s -- .`, then carry on from it.", r.Ref, r.Ref)
	}
	return fmt.Sprintf(`
%s resumed this ticket after afm held it: %s
Their note for you: %s
%s
`, r.By, cmp.Or(r.Reason, "(no reason was recorded)"), cmp.Or(r.Note, "(no note)"), work)
}
