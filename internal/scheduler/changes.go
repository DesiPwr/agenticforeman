package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Events of a rebuild on a new contract version. EventContractChangeRebuild
// is written when a consumer whose pull request is open goes back to
// building, with a rebuildBody; EventContractChangeRebuilt once the
// rebuild republished it, and EventContractChangeRebuildStopped when it
// stalled or was interrupted instead, each with a rebuiltBody.
const (
	EventContractChangeRebuild        = hub.EventContractChangeRebuild
	EventContractChangeRebuilt        = hub.EventContractChangeRebuilt
	EventContractChangeRebuildStopped = hub.EventContractChangeRebuildStopped
)

type rebuildBody struct {
	PR         int      `json:"pr"`
	Surfaces   []string `json:"surfaces"`
	ToVersions []int    `json:"to_versions"`
}

type rebuiltBody struct {
	PR     int    `json:"pr"`
	Reason string `json:"reason,omitempty"`
}

// checkPaused sends each open pull request whose ticket a new contract
// version paused back to its builder, once a poll: a paused consumer that
// already finished would otherwise never see the change (docs/design.md,
// Changing a frozen contract). One conflicting with the base waits for its
// base update, which runs first.
func (s *Scheduler) checkPaused(ctx context.Context, l *loop) {
	if s.d.Surfaces == nil || !l.pauseDue || l.stopErr != nil {
		return
	}
	l.pauseDue = false
	for _, key := range slices.Sorted(maps.Keys(l.waiting)) {
		if len(l.waiting[key].conflicts) > 0 {
			continue
		}
		pauses, err := s.d.Surfaces.OpenPauses(ctx, s.cfg.RunID, key)
		if err != nil {
			s.log.Warn("read contract pauses", "ticket", key, "err", err)
			continue
		}
		if len(pauses) == 0 || !s.mayUpdate(ctx, l, key) {
			continue
		}
		w := l.waiting[key]
		delete(l.waiting, key)
		delete(l.awaiting, key)
		l.inflight[key] = true
		s.rebuildEvent(ctx, key, w.pr, pauses)
		rctx := l.stoppableRound(ctx, key)
		go func() { l.results <- s.rebuild(rctx, w, pauses) }()
	}
}

func (s *Scheduler) rebuildEvent(ctx context.Context, key string, pr int, pauses []store.Pause) {
	b := rebuildBody{PR: pr}
	for _, p := range pauses {
		b.Surfaces = append(b.Surfaces, p.Surface)
		b.ToVersions = append(b.ToVersions, p.ToVersion)
	}
	s.changeEvent(ctx, key, EventContractChangeRebuild, b)
	s.log.Info("contract changed under an open pull request; back to building", "ticket", key, "pr", pr, "surfaces", b.Surfaces)
}

func (s *Scheduler) changeEvent(ctx context.Context, key, kind string, v any) {
	body, err := json.Marshal(v)
	if err == nil {
		_, err = s.d.Store.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: s.cfg.RunID, Kind: kind, Subject: key, Body: string(body)})
	}
	if err != nil {
		s.log.Warn("record contract rebuild", "ticket", key, "kind", kind, "err", err)
	}
}

// rebuild resumes the builder with the contract's difference, reviews the
// result and pushes it again. Anything that goes wrong stalls the ticket
// with its worktree kept, as a CI fix does; stopping afm interrupts it.
// Either way the rebuild's end is recorded, so its state moves on.
func (s *Scheduler) rebuild(ctx context.Context, w waitingPR, pauses []store.Pause) result {
	if r, ok := s.onPinnedWorker(ctx, w, func() string { return adaptPrompt(w.pr, pauses) }, w.ci.rounds); ok {
		return s.rebuiltOnWorker(ctx, w, r)
	}
	j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr}
	pr, err := j.adapt(ctx, pauses)
	if err == nil {
		s.changeEvent(ctx, w.t.Key, EventContractChangeRebuilt, rebuiltBody{PR: pr.Number})
		return result{key: w.t.Key, t: w.t, sb: j.sb, pr: &pr, session: j.session, ciRounds: w.ci.rounds}
	}
	s.changeEvent(ctx, w.t.Key, EventContractChangeRebuildStopped, rebuiltBody{PR: w.pr, Reason: err.Error()})
	if ctx.Err() != nil {
		j.interrupt(ctx, err)
	} else {
		j.stall(ctx, err)
	}
	return result{key: w.t.Key, sb: j.sb, err: err}
}

func (j *job) adapt(ctx context.Context, pauses []store.Pause) (github.PR, error) {
	s := j.s
	pr, _, err := j.redo(ctx, "a contract changed under pull request", "adapting to the new contract", adaptPrompt(j.pr, pauses),
		func(ctx context.Context) error {
			open, err := s.d.Surfaces.OpenPauses(ctx, s.cfg.RunID, j.t.Key)
			if err != nil {
				return fmt.Errorf("check the contract pauses after adapting: %w", err)
			}
			if len(open) > 0 {
				return fmt.Errorf("the builder finished without acknowledging the contract change: %s", hub.DescribeOpen(pauseMessages(open)))
			}
			return nil
		})
	if err != nil {
		return github.PR{}, err
	}
	j.comment(ctx, fmt.Sprintf("A contract this ticket builds against changed while pull request %s was open (%s). "+
		"The builder adapted to the new version, the review gate passed again, and CI runs on the new commit.", pr.URL, pauseList(pauses)))
	return pr, nil
}

// redo sends an open pull request's ticket back to building: its builder
// session goes on in a new worktree with prompt, then check (if any), the
// review gate and the push run again. why says what sent it back and doing
// what the builder was doing, for errors. It returns the pull request and
// the builder's summary of what it did.
func (j *job) redo(ctx context.Context, why, doing, prompt string, check func(ctx context.Context) error) (github.PR, string, error) {
	j.saveState(ctx, StateBuilding, j.pr)
	// The worktree was torn down when the pull request opened, or since.
	sb, err := j.prSandbox(ctx)
	if sb.Dir != "" {
		j.sb = sb
	}
	if err != nil {
		return github.PR{}, "", fmt.Errorf("%s %d; recreate the worktree: %w", why, j.pr, err)
	}
	if j.session == "" {
		return github.PR{}, "", fmt.Errorf("%s %d and there is no builder session to resume", why, j.pr)
	}
	res, err := j.resumeAnswered(ctx, prompt)
	switch {
	case unanswered(err):
		return github.PR{}, "", fmt.Errorf("%s: %w", doing, err)
	case err != nil:
		return github.PR{}, "", fmt.Errorf("%s: builder failed: %w", doing, err)
	case res.Report == nil:
		return github.PR{}, "", fmt.Errorf("%s: builder ended with no afm-report block", doing)
	case res.Report.Status != "done":
		return github.PR{}, "", fmt.Errorf("%s: builder reported %s: %s", doing, res.Report.Status, res.Report.Summary)
	}
	if check != nil {
		if err := check(ctx); err != nil {
			return github.PR{}, "", err
		}
	}
	if err := j.review(ctx); err != nil {
		return github.PR{}, "", fmt.Errorf("review after %s: %w", doing, err)
	}
	pr, err := j.publish(ctx, "")
	return pr, res.Report.Summary, err
}

// prSandbox makes the worktree of an open pull request's ticket again on
// the pull request's branch, from the local or remote branch, so its
// builder goes on with the work the pull request has. A branch
// afm does not know is named as for a new build.
func (j *job) prSandbox(ctx context.Context) (sandbox.Sandbox, error) {
	if j.sb.Branch != "" {
		return j.lane().Sandboxes.CreateOn(ctx, j.t.Key, j.sb.Branch) //nolint:wrapcheck // redo wraps
	}
	return j.lane().Sandboxes.Create(ctx, j.t.Key, j.t.Title) //nolint:wrapcheck // as above
}

func adaptPrompt(pr int, pauses []store.Pause) string {
	var b strings.Builder
	fmt.Fprintf(&b, "A contract you build against changed while your pull request %d was open, so it goes back to building:\n", pr)
	for _, p := range pauses {
		fmt.Fprintf(&b, "\n### message %d: %s v%d to v%d\n\n%s\n", p.MessageID, p.Surface, p.FromVersion, p.ToVersion, p.Body)
	}
	b.WriteString("\nAdapt your work to the new version (read it with contract_get), test-first where a test is missing, " +
		"make sure the repo's checks pass here, and commit. Then acknowledge each message above with the hub's ack tool. " +
		"If you cannot adapt, report blocked and say why. Never push, rebase or force push: afm pushes once the review gate passes. " +
		"End with your afm-report block.")
	return b.String()
}

func pauseMessages(ps []store.Pause) []store.Message {
	out := make([]store.Message, len(ps))
	for i, p := range ps {
		out[i] = store.Message{ID: p.MessageID, From: hub.RoleArchitect, Body: p.Body}
	}
	return out
}

func pauseList(ps []store.Pause) string {
	parts := make([]string, len(ps))
	for i, p := range ps {
		parts[i] = fmt.Sprintf("%s v%d to v%d", p.Surface, p.FromVersion, p.ToVersion)
	}
	return strings.Join(parts, ", ")
}
