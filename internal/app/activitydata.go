package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// feedLook is how many of a run's newest events the feed reads to find
// its latest steps: most of a run's events are no ticket's step.
const feedLook = 400

// epicActivity is what afm does on an epic now and what comes next, for
// the page or card showing stage (and outcome, on a card no run builds):
// its page e, what it needs of the person, the document afm follows for it
// (zero when it follows none) and its runs, newest first.
func (b *backend) epicActivity(ctx context.Context, stage, outcome string, e api.Epic, needs api.NeedsMe,
	f store.IntakeFollow, runs []store.Run) (api.Activity, error) {
	in := activityIn{stage: stage, epic: e, needs: needs, outcome: outcome, loc: time.Local, planAt: b.epicPlans.since(e.Epic)}
	if f.Error != "" && f.StoppedAt.IsZero() {
		in.readError, in.readAt, in.retryAt = f.Error, f.CheckedAt, f.CheckedAt.Add(b.readEvery())
	}
	var err error
	if in.since, err = b.stageSince(ctx, stage, e, needs, f, runs); err != nil {
		return api.Activity{}, err
	}
	build, ok, err := b.buildOf(ctx, stage, e, runs)
	if err != nil {
		return api.Activity{}, err
	}
	if ok {
		in.build = &build
	}
	a := nowNext(in)
	if in.build == nil || in.build.run.State != store.RunRunning {
		return a, nil
	}
	evs, err := b.st.RecentEvents(ctx, in.build.run.ID, feedLook)
	if err != nil {
		return api.Activity{}, err //nolint:wrapcheck // the store says what it was doing
	}
	a.Feed = feed(in.build.run, in.build.tickets, evs)
	return a, nil
}

// readEvery is how often followed documents are read.
func (b *backend) readEvery() time.Duration {
	if d := time.Duration(b.followEvery.Load()); d > 0 {
		return d
	}
	return FollowInterval
}

// stageSince is when the epic's stage began, as far as afm's records say;
// zero when they do not. A stage whose agent is at work carries its own
// start in e, and building its run's.
func (b *backend) stageSince(ctx context.Context, stage string, e api.Epic, needs api.NeedsMe, f store.IntakeFollow,
	runs []store.Run) (time.Time, error) {
	switch stage {
	case api.EpicReading:
		return f.CreatedAt, nil
	case api.EpicWaiting, api.EpicDraftsReady:
		// The latest version's agents last stopped then: review asked, or
		// drafting ended.
		if e.Intake == 0 {
			return time.Time{}, nil
		}
		d, err := b.st.GetIntake(ctx, e.Intake)
		if err != nil {
			return time.Time{}, apiErr(err)
		}
		return d.StageAt, nil
	case api.EpicPlanning:
		if at := b.epicPlans.since(e.Epic); !at.IsZero() {
			return at, nil
		}
		if i := slices.IndexFunc(runs, func(r store.Run) bool { return r.State == store.RunPlanned }); i >= 0 {
			return runs[i].StartedAt, nil
		}
	case api.EpicPlanWaiting:
		if p := firstNeed(needs, api.NeedPlan); p != nil {
			saved, err := b.st.GetPlan(ctx, p.Run)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return time.Time{}, err //nolint:wrapcheck // the store says what it was doing
			}
			return saved.CreatedAt, nil
		}
	}
	return time.Time{}, nil
}

// buildOf is the run an epic builds with and its tickets: the one running,
// else, while the epic shows building with no run going, the one whose
// tickets wait to merge. ok is false when there is none.
func (b *backend) buildOf(ctx context.Context, stage string, e api.Epic, runs []store.Run) (build buildNow, ok bool, err error) {
	i := slices.IndexFunc(runs, func(r store.Run) bool { return r.State == store.RunRunning })
	if i < 0 && stage == api.EpicBuilding {
		i = slices.IndexFunc(runs, func(r store.Run) bool { return e.BuildRun == 0 || r.ID == e.BuildRun })
	}
	if i < 0 {
		return buildNow{}, false, nil
	}
	ts, err := b.st.ListTickets(ctx, runs[i].ID)
	if err != nil {
		return buildNow{}, false, fmt.Errorf("read run %d's tickets for its epic's activity: %w", runs[i].ID, err)
	}
	w, err := b.trackerWait(ctx, runs[i])
	if err != nil {
		return buildNow{}, false, fmt.Errorf("read whether run %d waits on the tracker: %w", runs[i].ID, err)
	}
	return buildNow{run: runs[i], tickets: ts, trackerWait: w}, true, nil
}

// HomePulse is a fingerprint of what Home and the epics' pages show: the
// store's records and the plans this server is making.
func (b *backend) HomePulse(ctx context.Context) (string, error) {
	p, err := b.st.Pulse(ctx)
	if err != nil {
		return "", err //nolint:wrapcheck // the store says what it was doing
	}
	return fmt.Sprintf("%s/%d", p, b.epicPlans.pulse()), nil
}
