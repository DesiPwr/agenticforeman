package scheduler

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Retitler reads and corrects a ticket's pull request title. A lane's
// shipper that is one has a CI check refusing the title corrected by afm,
// not sent to the builder, who fixes code. *ship.Publisher is one.
type Retitler interface {
	PRTitle(ctx context.Context, pr int) (string, error)
	// Retitle sets the title to its shape and returns it, or returns empty
	// when the title was in shape already.
	Retitle(ctx context.Context, key, title string, pr int, files []string) (string, error)
}

// whyTitle is why a failed check got a rerun after a retitle.
const whyTitle = "its log names the pull request's title, so afm retitled it to its shape and ran the check again"

// namingFailures are a head's failed checks split by what failed: the
// pull request's title, the branch's name, or the rest. A check fails on a
// name when its log, or that of a job that failed with it, names the
// title (or one afm replaced) or the branch and none of the changed files.
type namingFailures struct {
	title, branch, rest []github.FailedCheck
}

func splitNaming(st github.CIStatus, title string, titles []string, branch string) namingFailures {
	var out namingFailures
	for _, f := range st.Failed {
		log := allLogs(f)
		switch {
		case namesAFile(log, st.Changed):
			out.rest = append(out.rest, f)
		case slices.ContainsFunc(append([]string{title}, titles...), func(t string) bool { return t != "" && strings.Contains(log, t) }):
			out.title = append(out.title, f)
		case branch != "" && strings.Contains(log, branch):
			out.branch = append(out.branch, f)
		default:
			out.rest = append(out.rest, f)
		}
	}
	return out
}

// ciNaming acts on the checks that failed on the pull request's title or
// branch name, and returns the failures left for a rerun or a fix round. A
// title is corrected from its shape and the check run again; a branch, which
// cannot be renamed under an open pull request, and a title in shape still
// refused, are put to the person. acted says a check was run again, so the
// rest wait for its result.
func (s *Scheduler) ciNaming(ctx context.Context, l *loop, key string, st github.CIStatus) (rest []github.FailedCheck, acted bool) {
	rt, ok := s.lane(key).Shipper.(Retitler)
	if !ok {
		return st.Failed, false
	}
	w := l.waiting[key]
	title, err := rt.PRTitle(ctx, w.pr)
	if err != nil {
		s.log.Warn("read the pull request's title", "ticket", key, "pr", w.pr, "err", err)
		return st.Failed, false
	}
	nf := splitNaming(st, title, w.ci.titles, w.sb.Branch)
	if len(nf.branch) > 0 {
		s.tellNaming(ctx, l, key, fmt.Sprintf("CI check %s on pull request #%d fails on the branch name %s. "+
			"afm cannot rename the branch of an open pull request; rename it, or change the check, then close the pull request for afm to open it again.",
			list(checkNames(nf.branch)), w.pr, w.sb.Branch))
	}
	if len(nf.title) == 0 {
		return nf.rest, false
	}
	set, err := rt.Retitle(ctx, key, w.t.Title, w.pr, st.Changed)
	switch {
	case err != nil:
		s.log.Warn("retitle the pull request", "ticket", key, "pr", w.pr, "err", err)
		return nf.rest, false
	case set == "":
		s.tellNaming(ctx, l, key, fmt.Sprintf("CI check %s on pull request #%d refuses its title %q, which is in the shape afm names titles by. "+
			"Correct the title or the shape in the repo's conventions.", list(checkNames(nf.title)), w.pr, title))
		return nf.rest, false
	}
	w = l.waiting[key]
	w.ci.titles = append(w.ci.titles, title)
	l.waiting[key] = w
	s.rerunNamed(ctx, l, key, nf.title, set)
	return nf.rest, true
}

// rerunNamed runs the checks that refused the old title again, so they see
// the new one, and records the retitle. A workflow that runs on an edited
// pull request starts again by itself as well.
func (s *Scheduler) rerunNamed(ctx context.Context, l *loop, key string, checks []github.FailedCheck, title string) {
	w := l.waiting[key]
	if w.ci.reran == nil {
		w.ci.reran = map[string]int64{}
	}
	why := map[string]string{}
	for _, f := range checks {
		why[f.Name] = whyTitle
		if f.JobID == 0 {
			continue
		}
		if err := s.lane(key).CI.Rerun(ctx, f.JobID); err != nil {
			s.log.Warn("rerun a check after a retitle", "ticket", key, "check", f.Name, "err", err)
			continue
		}
		w.ci.reran[f.Name] = f.JobID
	}
	l.waiting[key] = w
	s.ciSay(ctx, l, key, EventCIRetitle, ciBody{Checks: checkNames(checks), Why: why, Title: title})
}

// tellNaming puts a naming failure the builder cannot fix in the person's
// inbox, once a head.
func (s *Scheduler) tellNaming(ctx context.Context, l *loop, key, body string) {
	w := l.waiting[key]
	if slices.Contains(w.ci.told, body) {
		return
	}
	w.ci.told = append(w.ci.told, body)
	l.waiting[key] = w
	s.log.Warn("CI fails on a name", "ticket", key, "pr", w.pr, "detail", body)
	if s.d.Questions == nil {
		return
	}
	m := store.Message{RunID: s.cfg.RunID, From: conductor, To: hub.Operator, Kind: store.KindInfo, Body: key + ": " + body}
	if _, err := s.d.Questions.SendMessage(context.WithoutCancel(ctx), m); err != nil {
		s.log.Warn("tell the person of a naming failure", "ticket", key, "err", err)
	}
}
