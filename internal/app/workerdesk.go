package app

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// conductorEligible are the checks every worker machine passes before it
// is given work of a run (scheduler.machine-placement v2): each part of
// the placement rules that limits where work goes adds one line here.
var conductorEligible = []conductor.Eligibility{
	conductor.RepoAllowed, // Approved for the run's repo
}

// workerDesk is the server's one desk, made when first used.
type workerDesk struct {
	once sync.Once
	desk *conductor.Desk
}

// desk is the server's desk, which hands tickets to worker machines.
func (b *backend) desk() *conductor.Desk {
	b.workers.once.Do(func() {
		gh := b.cfg.GitHub
		prs := b.cfg.WorkerPRs
		if prs == nil {
			prs = func(repo string) (conductor.PROpener, error) {
				if gh == nil {
					return nil, fmt.Errorf("this server reaches no GitHub for %s", repo)
				}
				return gh.Client(repo) //nolint:wrapcheck // the pool says what failed
			}
		}
		b.workers.desk = conductor.New(b.st, conductor.Config{
			GitHub:   prs,
			Eligible: conductorEligible,
			Log:      b.cfg.Log,
		})
	})
	return b.workers.desk
}

// machineAuth is the per-machine check every worker build route runs
// first, after the API's own (a machine key, or the operator's token): a
// machine passes when the conductor holds it and it was neither refused
// nor removed.
func (b *backend) machineAuth(r *http.Request, name string) error {
	m, err := b.st.MachineByName(r.Context(), name)
	if err != nil {
		return fmt.Errorf("machine %q: %w", name, api.ErrNotFound)
	}
	if slices.Contains([]string{store.MachineAsked, store.MachineDeclined, store.MachineRemoved}, m.State) {
		return fmt.Errorf("machine %s is %s, so it is not served: %w", name, m.State, api.ErrForbidden)
	}
	return nil
}

// WorkerWork answers a machine asking for work.
func (b *backend) WorkerWork(ctx context.Context, name string, r *workerproto.WorkRequest) (*workerproto.WorkGrant, error) {
	return b.desk().Work(ctx, name, r) //nolint:wrapcheck // the desk says what failed
}

// WorkerEvent keeps a leased ticket's event.
func (b *backend) WorkerEvent(ctx context.Context, name string, e *workerproto.EventReport) error {
	return b.desk().Event(ctx, name, e) //nolint:wrapcheck // as above
}

// WorkerResult takes a leased ticket's result.
func (b *backend) WorkerResult(ctx context.Context, name string, r *workerproto.Result) error {
	return b.desk().Result(ctx, name, r) //nolint:wrapcheck // as above
}

// WorkerHub answers an agent's hub call on a worker.
func (b *backend) WorkerHub(ctx context.Context, name string, c *workerproto.HubCall) ([]byte, error) {
	return b.desk().Hub(ctx, name, c) //nolint:wrapcheck // as above
}

// WorkerHook decides a hook of an agent on a worker.
func (b *backend) WorkerHook(ctx context.Context, name string, c *workerproto.HookCall) ([]byte, error) {
	return b.desk().Hook(ctx, name, c) //nolint:wrapcheck // as above
}

// WorkerPush says whether a machine may push its leased branch.
func (b *backend) WorkerPush(ctx context.Context, name string, p *workerproto.PushRequest) error {
	return b.desk().Push(ctx, name, p) //nolint:wrapcheck // as above
}

// WorkerLeaseEvents are a leased ticket's events after an id.
func (b *backend) WorkerLeaseEvents(ctx context.Context, name, lease string, after int64) ([]api.Event, error) {
	evs, err := b.desk().LeaseEvents(ctx, name, lease, after)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	out := make([]api.Event, len(evs))
	for i, e := range evs {
		out[i] = api.Event{ID: e.ID, RunID: e.RunID, Kind: e.Kind, Subject: e.Subject, Body: e.Body, At: e.CreatedAt}
	}
	return out, nil
}
