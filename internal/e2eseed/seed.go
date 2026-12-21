// Package e2eseed fills an end-to-end server's store with what a run
// reaches only over hours or on a real GitHub, so the server's operator
// feed holds every kind of item: a pull request in review GitHub
// cannot read, one waiting on approval, a stalled ticket, a stopped tracker
// filing, low disk, a ticket waiting for disk, a watched base, a question
// and a message, a ticket no project can take, a run over its usage limit,
// an answer its run never applied, a followed document with no version, a
// draft found stuck and a watched base whose CI was cancelled.
// The e2e suite (web/e2e) runs it through cmd/afm-e2e-seed against each
// server's store while the server runs; SQLite lets both write.
package e2eseed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/app"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Seed opens the store at path and adds the runs, tickets, events,
// messages and records that raise each item. repo is the GitHub repo of
// the server's kept project.
func Seed(ctx context.Context, path, repo string) error {
	if path == "" || repo == "" {
		return errors.New("seed: a store and a repo are both needed")
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		return fmt.Errorf("seed: %w", err)
	}
	defer func() { _ = st.Close() }()
	s := seeder{st: st, repo: repo}
	for _, step := range []func(context.Context) error{s.running, s.stopped, s.finished, s.outside, s.circular, s.gizmos, s.drafts} {
		if err := step(ctx); err != nil {
			return fmt.Errorf("seed: %w", err)
		}
	}
	return nil
}

type seeder struct {
	st   *store.Store
	repo string
}

// running is a run nothing drives, over its usage limit, with a pull
// request GitHub cannot read, a stalled ticket, a stopped tracker filing,
// low disk, a ticket waiting for disk, and a builder's question and the
// architect's message to the operator.
func (s seeder) running(ctx context.Context) error {
	r, err := s.st.CreateRun(ctx, store.Run{Epic: "Seeded", StartedBy: "e2e", State: store.RunRunning, Repo: s.repo})
	if err != nil {
		return fmt.Errorf("create the seeded run: %w", err)
	}
	if err := s.approvedPlan(ctx, r.ID, plan.Ticket{Key: "DEV-101"}, plan.Ticket{Key: "DEV-103"}, plan.Ticket{Key: "DEV-105"}); err != nil {
		return err
	}
	// The plan usage the e2e suite's fake claude reports is 12%, over 5%.
	if err := s.st.SetRunLimits(ctx, r.ID, 0.05, 0.99); err != nil {
		return fmt.Errorf("limit the seeded run: %w", err)
	}
	for _, t := range []store.Ticket{
		{RunID: r.ID, Key: "DEV-101", State: scheduler.StateReview, Branch: "afm/dev-101", PR: 101},
		{RunID: r.ID, Key: "DEV-103", State: scheduler.StateStalled, Branch: "afm/dev-103"},
	} {
		if err := s.st.SaveTicket(ctx, t); err != nil {
			return fmt.Errorf("save %s: %w", t.Key, err)
		}
	}
	if err := s.events(ctx, r.ID); err != nil {
		return err
	}
	return s.messages(ctx, r.ID)
}

func (s seeder) approvedPlan(ctx context.Context, run int64, tickets ...plan.Ticket) error {
	body, err := json.Marshal(plan.Derive(nil, tickets, nil))
	if err != nil {
		return fmt.Errorf("write run %d's plan: %w", run, err)
	}
	if err := s.st.SavePlan(ctx, run, string(body)); err != nil {
		return fmt.Errorf("save run %d's plan: %w", run, err)
	}
	if err := s.st.ApprovePlan(ctx, run, "e2e"); err != nil {
		return fmt.Errorf("approve run %d's plan: %w", run, err)
	}
	return nil
}

// events records why DEV-103 stalled, the stopped tracker filing, DEV-105
// waiting for disk, a watched base and a low disk sample.
func (s seeder) events(ctx context.Context, run int64) error {
	sample := resources.Sample{RunID: run, Machine: resources.Machine{
		Disk: &disk.Space{HostFree: 3 * disk.GB, DockerFree: 2 * disk.GB, Docker: true}}}
	for _, e := range []struct {
		kind, subject string
		body          any
	}{
		{scheduler.EventStalled, "DEV-103", map[string]string{"reason": "no report twice", "ref": "refs/afm/recovery/DEV-103/1"}},
		{scheduler.EventTrackerFilingStopped, scheduler.TrackerFilingSubject, nil},
		{scheduler.EventCapacityWaiting, "DEV-105", map[string]string{"check": capacity.CheckDisk, "reason": "low disk: 2 GB free in Docker, under 20 GB"}},
		// release, not main: a red base holds the pull requests into it.
		{app.EventBaseWatched, "DEV-101", map[string]string{"repo": s.repo, "base": "release"}},
		// staging, whose CI a person cancelled: said, but not as red.
		{app.EventBaseWatched, "DEV-101", map[string]string{"repo": s.repo, "base": "staging"}},
		{resources.EventSampled, "run", sample},
	} {
		body := ""
		if e.body != nil {
			b, err := json.Marshal(e.body)
			if err != nil {
				return fmt.Errorf("write the %s event: %w", e.kind, err)
			}
			body = string(b)
		}
		if _, err := s.st.AppendEvent(ctx, store.Event{RunID: run, Kind: e.kind, Subject: e.subject, Body: body}); err != nil {
			return fmt.Errorf("record the %s event: %w", e.kind, err)
		}
	}
	return nil
}

func (s seeder) messages(ctx context.Context, run int64) error {
	for _, m := range []store.Message{
		{RunID: run, From: "builder-DEV-101", To: "operator", Kind: store.KindQuestion, Body: "which widget size is the default?"},
		{RunID: run, From: "architect", To: "operator", Kind: store.KindInfo, Body: "DEV-105 waits for disk"},
	} {
		if _, err := s.st.SendMessage(ctx, m); err != nil {
			return fmt.Errorf("send %s's message: %w", m.From, err)
		}
	}
	// An open decision the e2e suite answers with the option afm does not
	// recommend; the seeded architect's other one is answered by
	// the inbox flow.
	if _, err := s.st.FilePersonDecision(ctx, store.PersonDecision{RunID: run, Asker: "architect", Kind: store.PersonDecisionOperator,
		Question: "Which widget size is the default?", Tickets: []string{"DEV-105"}, Options: []string{"Small", "Large"},
		Recommended: 1, Reason: "the criteria name small first"}); err != nil {
		return fmt.Errorf("file the running run's decision: %w", err)
	}
	return nil
}

// stopped is a stopped run whose pull request waits only on a person's
// approval, as afm last read it.
func (s seeder) stopped(ctx context.Context) error {
	r, err := s.st.CreateRun(ctx, store.Run{Epic: "Earlier", StartedBy: "e2e", State: store.RunStopped, Repo: s.repo})
	if err != nil {
		return fmt.Errorf("create the stopped run: %w", err)
	}
	if err := s.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-102", State: scheduler.StateReview, Branch: "afm/dev-102", PR: 102}); err != nil {
		return fmt.Errorf("save DEV-102: %w", err)
	}
	read := store.PRRead{Review: merge.ReviewRequired, Title: "feat: DEV-102", URL: fmt.Sprintf("https://github.com/%s/pull/102", s.repo)}
	if _, err := s.st.NotePRWaitRead(ctx, r.ID, "DEV-102", 102, "h102", store.PRWaitReview, "approval on GitHub", read); err != nil {
		return fmt.Errorf("record DEV-102's wait: %w", err)
	}
	return nil
}

// gizmos is a running run in a repo of its own, acme/gizmos, whose DEV-109
// is in review: its pull request #109 is alone in its repo's merge line,
// so with GitHub answering it as green and approved it is a Merge item the
// e2e suite merges, leaving the seeded run's DEV-101 open for the Work
// screen's flows.
func (s seeder) gizmos(ctx context.Context) error {
	r, err := s.st.CreateRun(ctx, store.Run{Epic: "Gizmos", StartedBy: "e2e", State: store.RunRunning, Repo: "acme/gizmos"})
	if err != nil {
		return fmt.Errorf("create the gizmos run: %w", err)
	}
	if err := s.approvedPlan(ctx, r.ID, plan.Ticket{Key: "DEV-109"}); err != nil {
		return err
	}
	if err := s.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-109", State: scheduler.StateReview, Branch: "afm/dev-109", PR: 109}); err != nil {
		return fmt.Errorf("save DEV-109: %w", err)
	}
	return nil
}

// drafts is a running run in a repo of its own, acme/drafts, whose DEV-110
// has a draft pull request afm already found stuck on its head h110: green,
// and still a draft. With GitHub answering it so, its read keeps it stuck,
// a person's to look at.
func (s seeder) drafts(ctx context.Context) error {
	const repo = "acme/drafts"
	r, err := s.st.CreateRun(ctx, store.Run{Epic: "Drafts", StartedBy: "e2e", State: store.RunRunning, Repo: repo})
	if err != nil {
		return fmt.Errorf("create the drafts run: %w", err)
	}
	if err := s.approvedPlan(ctx, r.ID, plan.Ticket{Key: "DEV-110"}); err != nil {
		return err
	}
	if err := s.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-110", State: scheduler.StateReview, Branch: "afm/dev-110", PR: 110}); err != nil {
		return fmt.Errorf("save DEV-110: %w", err)
	}
	read := store.PRRead{Review: merge.ReviewRequired, Title: "feat: DEV-110", URL: "https://github.com/" + repo + "/pull/110", Draft: true}
	why := "is green and still a draft: afm has not marked it ready for review, as GitHub refused to; fix that, or mark it ready on GitHub"
	if _, err := s.st.NotePRWaitRead(ctx, r.ID, "DEV-110", 110, "h110", store.PRWaitStuck, why, read); err != nil {
		return fmt.Errorf("record DEV-110 stuck: %w", err)
	}
	return nil
}

// circular is a running run whose merge order waits in a circle: by its
// plan DEV-107 merges after DEV-108, and DEV-108 is held until DEV-107
// merges, so only a person merging DEV-107 ahead of its order breaks it
// . afm finds the circle when it reads pull request #107, which
// the e2e suite's GitHub answers as approved and green. It is a
// run of its own so the seeded run's items stay as they are.
func (s seeder) circular(ctx context.Context) error {
	r, err := s.st.CreateRun(ctx, store.Run{Epic: "Circle", StartedBy: "e2e", State: store.RunRunning, Repo: s.repo})
	if err != nil {
		return fmt.Errorf("create the circular run: %w", err)
	}
	if err := s.approvedPlan(ctx, r.ID, plan.Ticket{Key: "DEV-108"}, plan.Ticket{Key: "DEV-107", DependsOn: []string{"DEV-108"}}); err != nil {
		return err
	}
	for _, t := range []store.Ticket{
		{RunID: r.ID, Key: "DEV-107", State: scheduler.StateReview, Branch: "afm/dev-107", PR: 107},
		{RunID: r.ID, Key: "DEV-108", State: scheduler.StateHeld, Branch: "afm/dev-108", Waits: "held until DEV-107 merges"},
	} {
		if err := s.st.SaveTicket(ctx, t); err != nil {
			return fmt.Errorf("save %s: %w", t.Key, err)
		}
	}
	return nil
}

// finished is a finished run that ended before it applied a person's answer.
func (s seeder) finished(ctx context.Context) error {
	r, err := s.st.CreateRun(ctx, store.Run{Epic: "Done", StartedBy: "e2e", State: "finished", Repo: s.repo})
	if err != nil {
		return fmt.Errorf("create the finished run: %w", err)
	}
	if err := s.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-104", State: scheduler.StateDone, Branch: "afm/dev-104", PR: 104}); err != nil {
		return fmt.Errorf("save DEV-104: %w", err)
	}
	d, err := s.st.FilePersonDecision(ctx, store.PersonDecision{RunID: r.ID, Asker: "architect", Kind: store.PersonDecisionOperator,
		Question: "Keep the widget sizes?", Tickets: []string{"DEV-104"}, Options: []string{"Keep them", "Drop them"},
		Recommended: 1, Reason: "nothing asks to drop them"})
	if err != nil {
		return fmt.Errorf("file the finished run's decision: %w", err)
	}
	if _, err := s.st.AnswerPersonDecision(ctx, d.ID, 1, "", "e2e"); err != nil {
		return fmt.Errorf("answer the finished run's decision: %w", err)
	}
	return nil
}

// outside is what needs a person outside runs: a ticket in a repo no kept
// project holds, and a followed document with no version.
func (s seeder) outside(ctx context.Context) error {
	if err := s.st.KeepUnplaced(ctx, store.Unplaced{Ticket: "DEV-106", Repo: "acme/elsewhere", Epic: "Seeded", By: "e2e"}); err != nil {
		return fmt.Errorf("keep DEV-106 unplaced: %w", err)
	}
	f, err := s.st.CreateFollow(ctx, store.IntakeFollow{Path: "/nowhere/roles.md", Name: "Roles", Epic: "Seeded", Format: "md", By: "e2e"})
	if err != nil {
		return fmt.Errorf("follow Roles: %w", err)
	}
	if err := s.st.RecordFollowRead(ctx, f.ID, store.FollowRead{Unversioned: "1.0"}); err != nil {
		return fmt.Errorf("record Roles' read: %w", err)
	}
	return nil
}
