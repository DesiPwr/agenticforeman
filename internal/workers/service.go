// Package workers is the conductor's side of worker machines joining
// : its join link, the join requests machines send with afm's
// recommendation, the operator's approvals, declines, changes and
// removals, and the check of each machine's key. It implements
// api.WorkerBackend over the store.
package workers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
)

// Config is what the service works from. Server is this server's name, as
// machines' servers name it; Servers are the conductor's servers, this one
// and its peers, and Repos the GitHub repos of this server's projects,
// both read on each request. Addresses are what the join link holds: where
// other machines reach the conductor's workers port; with none, no join
// link is made.
type Config struct {
	Store     *store.Store
	Identity  workerjoin.Identity
	Server    string
	Servers   func(ctx context.Context) []string
	Repos     func(ctx context.Context) ([]string, error)
	Addresses []string
	Version   string
	Now       func() time.Time
	Log       *slog.Logger
	// Reclaim takes a lease back when the operator pauses or removes its
	// machine: the conductor's desk, which also ends the build waiting on
	// it so its ticket is placed again. Nil takes it back in the record
	// alone.
	Reclaim Reclaimer
}

// Reclaimer takes a lease back, saying why. The conductor's desk is one.
type Reclaimer interface {
	Revoke(ctx context.Context, lease, why string) error
}

// Service does joining and approval over the store.
type Service struct {
	cfg Config
	// mu serialises the decisions on machines, so two people approving
	// at once cannot both approve, nor one approve what another removed.
	mu sync.Mutex
}

var _ api.WorkerBackend = (*Service)(nil)

// New checks cfg and returns a service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("workers: a store is required")
	}
	if cfg.Server == "" {
		return nil, errors.New("workers: this server's name is required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.Servers == nil {
		cfg.Servers = func(context.Context) []string { return nil }
	}
	if cfg.Repos == nil {
		cfg.Repos = func(context.Context) ([]string, error) { return nil, nil }
	}
	return &Service{cfg: cfg}, nil
}

func (s *Service) now() time.Time { return s.cfg.Now().UTC() }

// conductor is what this conductor offers work from: its servers, this
// one first, and its projects' repos.
func (s *Service) conductor(ctx context.Context) (workerjoin.Conductor, error) {
	servers := []string{s.cfg.Server}
	for _, n := range s.cfg.Servers(ctx) {
		if !slices.Contains(servers, n) {
			servers = append(servers, n)
		}
	}
	repos, err := s.cfg.Repos(ctx)
	if err != nil {
		return workerjoin.Conductor{}, fmt.Errorf("read this server's projects: %w", err)
	}
	repos = slices.Clone(repos)
	slices.Sort(repos)
	return workerjoin.Conductor{Servers: servers, Repos: slices.Compact(repos)}, nil
}

// refuse records a refused join or machine call, logging a failure to.
func (s *Service) refuse(ctx context.Context, who, what, detail string) {
	if who == "" {
		who = "(unnamed)"
	}
	if _, err := s.cfg.Store.AddWorkerRefusal(ctx, store.WorkerRefusal{Who: who, What: what, Detail: detail}); err != nil {
		s.cfg.Log.Warn("record a refused worker call", "who", who, "what", what, "err", err)
	}
}

// WorkerRefusals are the refused calls, oldest first.
func (s *Service) WorkerRefusals(ctx context.Context) ([]api.WorkerRefusal, error) {
	rs, err := s.cfg.Store.ListWorkerRefusals(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := make([]api.WorkerRefusal, 0, len(rs))
	for _, r := range rs {
		out = append(out, api.WorkerRefusal{Who: r.Who, What: r.What, Detail: r.Detail, At: r.At})
	}
	return out, nil
}

// storeErr maps the store's miss to the API's.
func storeErr(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: %w", err, api.ErrNotFound)
	}
	return err
}
