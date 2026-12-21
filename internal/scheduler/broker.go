package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ruled is how one request put to the architect ended.
type ruled struct {
	what  string
	ruled plan.Ruling
	err   error
	after func(ctx context.Context, l *loop, r ruled)
}

// request is one open request for the architect: a lease claim or a
// proposed contract. key names it in loop.tried.
type request struct {
	key    string
	what   string
	decide func(ctx context.Context) (plan.Ruling, error)
	after  func(ctx context.Context, l *loop, r ruled) // acts on the ruling, on the loop's goroutine
}

// broker puts the next open request to the architect, or to the DB agent
// for a claim on a surface it owns, one at a time, as the design has one
// architect per run. Claims go first: their builders are blocked at the edit
// guard while they wait. A request is put once per run; the agent decides
// it, or the conductor refuses it, before the turn returns.
func (s *Scheduler) broker(ctx context.Context, l *loop) {
	if (s.d.Architect == nil && s.d.DB == nil) || l.brokering || l.stopErr != nil {
		return
	}
	req, ok, err := s.nextRequest(ctx, l)
	if err != nil {
		s.log.Warn("read requests for the architect", "err", err)
		return
	}
	if !ok {
		return
	}
	l.tried[req.key] = true
	l.brokering = true
	s.log.Info("deciding", "request", req.what)
	go func() {
		ru, err := req.decide(ctx)
		l.rulings <- ruled{what: req.what, ruled: ru, err: err, after: req.after}
	}()
}

// nextRequest is the next request for the architect: claims, then builders'
// questions, then proposed contracts, then contract change requests, then
// answered decisions to apply, then stalls, which hold up no other ticket.
func (s *Scheduler) nextRequest(ctx context.Context, l *loop) (request, bool, error) {
	if s.d.Surfaces != nil {
		req, ok, err := s.nextClaim(ctx, l)
		if err != nil || ok || s.d.Architect == nil {
			return req, ok, err
		}
	}
	if s.d.Architect == nil {
		return request{}, false, nil
	}
	// A builder that asked may be waiting on the answer, as a claimant is.
	req, ok, err := s.nextQuestion(ctx, l)
	if err != nil || ok {
		return req, ok, err
	}
	if s.d.Surfaces != nil {
		req, ok, err = s.nextSurfaceRequest(ctx, l)
		if err != nil || ok {
			return req, ok, err
		}
	}
	// A ticket request is judged before a person reads it.
	req, ok, err = s.nextJudgement(ctx, l)
	if err != nil || ok {
		return req, ok, err
	}
	// A held ticket waits on an answered decision until it is applied.
	req, ok, err = s.nextApply(ctx, l)
	if err != nil || ok {
		return req, ok, err
	}
	req, ok = s.nextStall(ctx, l)
	return req, ok, nil
}

// nextClaim is the oldest lease claim not yet put to its decider this run:
// the DB agent for a surface it owns, the architect for the rest. With no
// DB agent the architect takes them all, and refuses those it does not own.
func (s *Scheduler) nextClaim(ctx context.Context, l *loop) (request, bool, error) {
	leases, err := s.d.Surfaces.ListLeases(ctx, s.cfg.RunID)
	if err != nil {
		return request{}, false, fmt.Errorf("list lease requests: %w", err)
	}
	surfaces, err := s.d.Surfaces.ListSurfaces(ctx, s.cfg.RunID)
	if err != nil {
		return request{}, false, fmt.Errorf("list surfaces: %w", err)
	}
	for _, le := range leases {
		key := fmt.Sprintf("lease %d", le.ID)
		if le.State != store.LeaseRequested || l.tried[key] {
			continue
		}
		c := plan.Claim{Lease: le, Ticket: planTicket(l, le.TicketKey)}
		what := fmt.Sprintf("%s claims %s", le.TicketKey, le.Surface)
		if s.d.DB != nil && ownedByDB(surfaces, le) {
			return request{key: key, what: what + " (DB agent)",
				decide: func(ctx context.Context) (plan.Ruling, error) { return s.d.DB.DecideClaim(ctx, c) }}, true, nil
		}
		if s.d.Architect == nil {
			continue
		}
		return request{key: key, what: what,
			decide: func(ctx context.Context) (plan.Ruling, error) { return s.d.Architect.DecideClaim(ctx, c) }}, true, nil
	}
	return request{}, false, nil
}

// ownedByDB reports whether the DB agent grants le's surface: the one of
// that name in le's repo, as another repo may have one of the same name.
func ownedByDB(surfaces []store.Surface, le store.Lease) bool {
	i := slices.IndexFunc(surfaces, func(sf store.Surface) bool { return sf.Repo == le.Repo && sf.Name == le.Surface })
	return i >= 0 && surfaces[i].Owner == hub.RoleDB
}

// nextSurfaceRequest is the oldest proposed contract, then contract change
// request, not yet put to the architect this run.
func (s *Scheduler) nextSurfaceRequest(ctx context.Context, l *loop) (request, bool, error) {
	pending, err := s.d.Surfaces.PendingContracts(ctx, s.cfg.RunID)
	if err != nil {
		return request{}, false, fmt.Errorf("list proposed contracts: %w", err)
	}
	for _, cv := range pending {
		key := fmt.Sprintf("contract %s v%d", cv.Surface, cv.Version)
		if l.tried[key] {
			continue
		}
		consumers, err := s.d.Surfaces.ConsumersOf(ctx, s.cfg.RunID, store.SurfaceRef(cv.Repo, cv.Surface))
		if err != nil {
			return request{}, false, fmt.Errorf("consumers of %s: %w", cv.Surface, err)
		}
		p := plan.Proposal{Contract: cv}
		for _, k := range consumers {
			p.Consumers = append(p.Consumers, planTicket(l, k))
		}
		return request{key: key, what: key + " proposed by " + cv.Author,
			decide: func(ctx context.Context) (plan.Ruling, error) { return s.d.Architect.DecideContract(ctx, p) }}, true, nil
	}
	return s.nextChange(ctx, l)
}

// nextChange is the oldest request to change a frozen contract not yet put
// to the architect this run.
func (s *Scheduler) nextChange(ctx context.Context, l *loop) (request, bool, error) {
	changes, err := s.d.Surfaces.PendingContractChanges(ctx, s.cfg.RunID)
	if err != nil {
		return request{}, false, fmt.Errorf("list contract change requests: %w", err)
	}
	for _, c := range changes {
		key := fmt.Sprintf("change %d", c.ID)
		if l.tried[key] {
			continue
		}
		consumers, err := s.d.Surfaces.ConsumersOf(ctx, s.cfg.RunID, store.SurfaceRef(c.Repo, c.Surface))
		if err != nil {
			return request{}, false, fmt.Errorf("consumers of %s: %w", c.Surface, err)
		}
		cr := plan.ChangeRequest{Change: c, Ticket: planTicket(l, c.TicketKey)}
		for _, k := range consumers {
			cr.Consumers = append(cr.Consumers, planTicket(l, k))
		}
		return request{key: key, what: fmt.Sprintf("%s asks to change %s v%d", c.TicketKey, c.Surface, c.FromVersion),
			decide: func(ctx context.Context) (plan.Ruling, error) { return s.d.Architect.DecideChange(ctx, cr) }}, true, nil
	}
	return request{}, false, nil
}

// planTicket is a ticket as the architect reads it, from what the tracker
// listed this run; one never listed is known by its key alone.
func planTicket(l *loop, key string) plan.Ticket {
	t, ok := l.known[key]
	if !ok {
		return plan.Ticket{Key: key}
	}
	return plan.Ticket{Key: t.Key, Title: t.Title, Description: t.Description}
}

// ruled takes a finished architect turn. An auth failure or the usage cap
// stops the run as a builder's would; any other failure is logged, and the
// request is not put again this run, so a broken store cannot loop.
func (s *Scheduler) ruled(ctx context.Context, l *loop, r ruled) {
	l.brokering = false
	if r.after != nil {
		defer r.after(ctx, l, r)
	}
	switch {
	case r.err == nil:
		s.log.Info("decided", "request", r.what, "decision", r.ruled.Decision, "reason", r.ruled.Reason, "by_conductor", r.ruled.ByConductor)
	case errors.Is(r.err, runtime.ErrAuth), errors.Is(r.err, runtime.ErrUsageCap):
		if l.stopErr == nil {
			l.stopErr = fmt.Errorf("run stopped by the architect deciding %s: %w", r.what, r.err)
		}
	default:
		s.log.Warn("architect could not decide", "request", r.what, "err", r.err)
	}
}

// contractsToWrite are the surfaces the ticket produces that others build
// against, whose contracts its builder must propose first.
func (s *Scheduler) contractsToWrite(ctx context.Context, t tracker.Ticket) ([]store.Surface, error) {
	if s.d.Surfaces == nil {
		return nil, nil
	}
	sfs, err := s.d.Surfaces.ProducedWithConsumers(ctx, s.cfg.RunID, t.Key)
	if err != nil {
		return nil, fmt.Errorf("read the surfaces %s produces: %w", t.Key, err)
	}
	return sfs, nil
}

// frozenElsewhere are the frozen contracts the ticket consumes from another
// repo of the run, whose text its builder is given.
func (s *Scheduler) frozenElsewhere(ctx context.Context, key string) ([]store.ContractVersion, error) {
	if s.d.Surfaces == nil {
		return nil, nil
	}
	cvs, err := s.d.Surfaces.FrozenFromOtherRepos(ctx, s.cfg.RunID, key)
	if err != nil {
		return nil, fmt.Errorf("read the contracts %s consumes from other repos: %w", key, err)
	}
	return cvs, nil
}
