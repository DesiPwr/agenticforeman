package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// mergeTicket merges a ticket of run r through the merger, which re-checks
// approval, checks and the order r's approved plan sets. outside answers
// for a producer not built in r: whether it is done (a nil done takes it
// as not done) and where its pull request stands. limit is the longest the
// merge may take; zero is merge.Limit. subject is the merge commit's
// title; empty leaves GitHub's own. mayLag lets it merge behind its base.
// skip, when set, drops producers key does not wait on, as one whose
// surface it only adds to.
func mergeTicket(ctx context.Context, st *store.Store, host merge.Host, outside outsideProducers, r store.Run, key, method, subject string,
	limit time.Duration, mayLag bool, skip func(merge.Producer) bool,
) (merge.Result, error) {
	m, err := orderMerger(ctx, st, host, outside, r, key, skip)
	if err != nil {
		return merge.Result{}, err
	}
	//nolint:wrapcheck // merge errors name the ticket and the reason
	return m.WithLimit(cmp.Or(limit, merge.Limit)).WithMayLag(mayLag).MergeAs(ctx, r.ID, key, method, subject)
}

// orderMerger is the merger afm merge checks key's order with: run r's
// approved plan, as tickets joined it, with skip dropping producers key
// does not wait on. The inbox and Home check order with it too, so what
// they list ready afm merge merges.
func orderMerger(ctx context.Context, st *store.Store, host merge.Host, outside outsideProducers, r store.Run, key string,
	skip func(merge.Producer) bool,
) (*merge.Merger, error) {
	saved, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return nil, err //nolint:wrapcheck // plan errors say what failed
	}
	if p, _, err = joinedPlan(ctx, st, r.ID, p); err != nil {
		return nil, err
	}
	return merge.New(host, st, skipProducers(merge.PlanProducers(p), key, skip), outside.done).
		WithPRState(outside.state).WithJoined(joinedTimes(st, r.ID)), nil
}

// skippedLines are the producers a merge did not wait for, as afm merge
// and the merge line say them; nil when it skipped none.
func skippedLines(skips []merge.Skip) []string {
	var out []string
	for _, s := range skips {
		out = append(out, "merged without waiting for "+s.String())
	}
	return out
}

// outsideProducers is what afm merge reads of a producer not built in the
// merging run: whether it is done, and its pull request's state.
type outsideProducers struct {
	done  merge.Done
	state merge.PRState
}

// skipProducers are producers, without those of key that skip drops.
func skipProducers(producers merge.Producers, key string, skip func(merge.Producer) bool) merge.Producers {
	if skip == nil {
		return producers
	}
	return func(k string) []merge.Producer {
		ps := producers(k)
		if k != key {
			return ps
		}
		return slices.DeleteFunc(slices.Clone(ps), skip)
	}
}

// trackerDone asks the tracker open opens whether a ticket has the status
// done. The tracker is opened on the first question, so a merge whose
// producers were all built in the run never needs it (nor LINEAR_API_KEY).
func trackerDone(open func() (ticketGetter, error), done string) merge.Done {
	var tr ticketGetter
	return func(ctx context.Context, key string) (bool, error) {
		if tr == nil {
			var err error
			if tr, err = open(); err != nil {
				return false, fmt.Errorf("open the tracker to read %s: %w", key, err)
			}
		}
		t, err := tr.Get(ctx, key)
		if err != nil {
			return false, fmt.Errorf("read %s from the tracker: %w", key, err)
		}
		return strings.EqualFold(t.Status, done), nil
	}
}

// runWithPR returns the newest run of repo (any repo when empty) in which
// the ticket has a pull request; a run whose ticket was built in repo as
// one of its with-repos is a run of repo too. The newest run overall will not do: it may
// be another repository's, whose pull request of the same number is a
// different one, or a run only planned so far. Runs are few, so they are
// read newest first.
func runWithPR(ctx context.Context, st *store.Store, repo, key string) (store.Run, error) {
	latest, err := st.LatestRun(ctx)
	if err != nil {
		return store.Run{}, err //nolint:wrapcheck // store errors say what failed
	}
	for id := latest.ID; id > 0; id-- {
		r, err := st.GetRun(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return store.Run{}, err //nolint:wrapcheck // as above
		}
		t, err := st.GetTicket(ctx, r.ID, key)
		if errors.Is(err, store.ErrNotFound) || (err == nil && (t.PR == 0 || !inRepo(r, t, repo))) {
			continue
		}
		if err != nil {
			return store.Run{}, err //nolint:wrapcheck // as above
		}
		return r, nil
	}
	return store.Run{}, fmt.Errorf("no run of %s has opened a pull request for %s: %w", cmp.Or(repo, "any repository"), key, store.ErrNotFound)
}

// inRepo is whether repo names run r or the repo its ticket t was built in,
// which may be one of the run's with-repos; an empty repo names any.
func inRepo(r store.Run, t store.Ticket, repo string) bool {
	return repo == "" || strings.EqualFold(r.Repo, repo) || strings.EqualFold(ticketRepo(r, t), repo)
}

// startEvents polls GitHub for the run's open pull requests every interval
// and writes what changes into the run's event stream. stop ends the polling
// and returns once it has, so the store can be closed after.
func startEvents(ctx context.Context, gh *github.Client, st *store.Store, runID int64, interval time.Duration, log *slog.Logger) (stop func()) {
	return startWatching(ctx, gh, st, runID, watching(st, runID), interval, log)
}

// startWatching is startEvents for the pull requests watched lists, all of
// them in gh's repo.
func startWatching(ctx context.Context, gh *github.Client, st *store.Store, runID int64, watched github.Watcher, interval time.Duration,
	log *slog.Logger) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		cfg := github.RunConfig{Interval: interval, Log: log}
		err := github.NewSource(gh).Run(ctx, cfg, watched, hubSink{st: st, runID: runID})
		// Run returns only when ctx ends or it cannot start. Either way no
		// more approvals or merges reach the run, which only the first means.
		if ctx.Err() == nil || !errors.Is(err, ctx.Err()) {
			log.Error("GitHub event source stopped; the run no longer sees approvals, checks or merges",
				"run", runID, "err", err)
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// watching lists the run's tickets whose pull request is open.
func watching(st *store.Store, runID int64) github.Watcher {
	return func(ctx context.Context) ([]github.Watch, error) {
		tickets, err := st.ListTickets(ctx, runID)
		if err != nil {
			return nil, err //nolint:wrapcheck // store errors say what failed
		}
		var out []github.Watch
		for _, t := range tickets {
			if t.State == scheduler.StateReview && t.PR != 0 {
				out = append(out, github.Watch{Key: t.Key, PR: t.PR})
			}
		}
		return out, nil
	}
}

// watchingIn lists the run's tickets in repo whose pull request is open: a
// pull request's number is its repo's own.
func watchingIn(st *store.Store, r store.Run, repo string) github.Watcher {
	return func(ctx context.Context) ([]github.Watch, error) {
		tickets, err := st.ListTickets(ctx, r.ID)
		if err != nil {
			return nil, err //nolint:wrapcheck // store errors say what failed
		}
		var out []github.Watch
		for _, t := range tickets {
			if t.State == scheduler.StateReview && t.PR != 0 && strings.EqualFold(ticketRepo(r, t), repo) {
				out = append(out, github.Watch{Key: t.Key, PR: t.PR})
			}
		}
		return out, nil
	}
}

// eventRepos are the GitHub repos a run's events are read from: the run's
// own first, then each other repo it holds.
func eventRepos(ctx context.Context, st *store.Store, r store.Run) ([]string, error) {
	held, err := st.RunRepos(ctx, r.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	out := []string{r.Repo}
	for _, h := range held {
		if !slices.ContainsFunc(out, func(s string) bool { return strings.EqualFold(s, h.Repo) }) {
			out = append(out, h.Repo)
		}
	}
	return out, nil
}

// hubSink writes GitHub events into a run's event stream, where the hub and
// anything following the run read them.
type hubSink struct {
	st    *store.Store
	runID int64
}

func (h hubSink) Emit(ctx context.Context, e github.Event) error {
	_, err := h.st.AppendEvent(ctx, store.Event{RunID: h.runID, Kind: e.Kind, Subject: e.Subject, Body: e.Body})
	return err //nolint:wrapcheck // store errors say what failed
}
