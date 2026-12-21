package githubtracker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Resolver names the repository, as owner/name, whose tickets carry the
// key prefix, wrapping tracker.ErrNotFound when none does.
type Resolver func(ctx context.Context, prefix string) (repo string, err error)

// Router is a tracker over several repositories' issues, one key prefix
// each, as a server with no pack has: each call goes to the repository its
// key's prefix, or its query's team, names. The workflow is one for all.
type Router struct {
	base    Config
	open    func(repo string) (API, error)
	resolve Resolver

	mu       sync.Mutex
	trackers map[string]*Tracker // by prefix and repo
}

// NewRouter returns a router whose trackers keep base's workflow, each
// calling GitHub through open's API for its repository.
func NewRouter(base Config, open func(repo string) (API, error), resolve Resolver) *Router {
	return &Router{base: base, open: open, resolve: resolve, trackers: map[string]*Tracker{}}
}

// prefixOf is the prefix of a key shaped PREFIX-123.
func prefixOf(key string) string {
	i := strings.LastIndex(key, "-")
	if i <= 0 {
		return ""
	}
	return key[:i]
}

func (r *Router) forPrefix(ctx context.Context, prefix string) (*Tracker, error) {
	if prefix == "" {
		return nil, fmt.Errorf("no key prefix names the repository: %w", tracker.ErrNotFound)
	}
	repo, err := r.resolve(ctx, prefix)
	if err != nil {
		return nil, fmt.Errorf("find the repository of %s tickets: %w", prefix, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	id := prefix + " " + strings.ToLower(repo)
	if t, ok := r.trackers[id]; ok {
		return t, nil
	}
	api, err := r.open(repo)
	if err != nil {
		return nil, fmt.Errorf("open GitHub for %s: %w", repo, err)
	}
	cfg := r.base
	cfg.Repo, cfg.Prefix = repo, prefix
	t, err := New(api, cfg)
	if err != nil {
		return nil, err
	}
	r.trackers[id] = t
	return t, nil
}

func (r *Router) forKey(ctx context.Context, key string) (*Tracker, error) {
	t, err := r.forPrefix(ctx, prefixOf(key))
	if err != nil {
		return nil, fmt.Errorf("ticket %s: %w", key, err)
	}
	return t, nil
}

// ListReady lists q.Team's repository, or, for picked keys, each key's.
// A key no repository has is left out.
func (r *Router) ListReady(ctx context.Context, q tracker.Query) (tracker.ReadySet, error) {
	if !q.Keyed() {
		t, err := r.forPrefix(ctx, q.Team)
		if err != nil {
			return tracker.ReadySet{}, fmt.Errorf("list %s tickets: %w", q.State, err)
		}
		return t.ListReady(ctx, q)
	}
	var cands []tracker.Candidate
	byPrefix := map[string][]string{}
	var order []string
	for _, k := range q.Keys {
		p := prefixOf(k)
		if _, ok := byPrefix[p]; !ok {
			order = append(order, p)
		}
		byPrefix[p] = append(byPrefix[p], k)
	}
	for _, p := range order {
		t, err := r.forPrefix(ctx, p)
		if errors.Is(err, tracker.ErrNotFound) {
			continue
		}
		if err != nil {
			return tracker.ReadySet{}, err
		}
		cs, err := t.picked(ctx, byPrefix[p])
		if err != nil {
			return tracker.ReadySet{}, err
		}
		cands = append(cands, cs...)
	}
	return tracker.ClassifyKeys(q.Keys, q.State, cands), nil
}

// Get fetches one ticket from its key's repository.
func (r *Router) Get(ctx context.Context, key string) (tracker.Ticket, error) {
	t, err := r.forKey(ctx, key)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("get: %w", err)
	}
	return t.Get(ctx, key)
}

// Comment comments on the ticket in its key's repository.
func (r *Router) Comment(ctx context.Context, key, body string) error {
	t, err := r.forKey(ctx, key)
	if err != nil {
		return fmt.Errorf("comment on %s: %w", key, err)
	}
	return t.Comment(ctx, key, body)
}

// Comments reads the ticket's comments from its key's repository.
func (r *Router) Comments(ctx context.Context, key string) ([]tracker.Comment, error) {
	t, err := r.forKey(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("comments on %s: %w", key, err)
	}
	return t.Comments(ctx, key)
}

// MoveTo moves the ticket in its key's repository.
func (r *Router) MoveTo(ctx context.Context, key, target string) error {
	t, err := r.forKey(ctx, key)
	if err != nil {
		return fmt.Errorf("move %s to %s: %w", key, target, err)
	}
	return t.MoveTo(ctx, key, target)
}

// Create makes the ticket in nt.Team's repository, or its parent's.
func (r *Router) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	prefix := nt.Team
	if prefix == "" {
		prefix = prefixOf(nt.Parent)
	}
	t, err := r.forPrefix(ctx, prefix)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("create %q: %w", nt.Title, err)
	}
	return t.Create(ctx, nt)
}

// FileQuestion files the question in the repository of the ticket it
// blocks, where the person who answers sees both.
func (r *Router) FileQuestion(ctx context.Context, q tracker.Question) (tracker.Ticket, error) {
	t, err := r.forPrefix(ctx, cmp.Or(q.Team, prefixOf(q.Blocks)))
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("file question %q: %w", q.Summary, err)
	}
	return t.FileQuestion(ctx, q)
}

// sameRepo is the tracker of both keys, which must share a repository:
// afm links tickets of one run, which live in one.
func (r *Router) sameRepo(ctx context.Context, from, to string) (*Tracker, error) {
	if prefixOf(from) != prefixOf(to) {
		return nil, fmt.Errorf("%s and %s are in different repositories: %w", from, to, tracker.ErrUnsupported)
	}
	return r.forKey(ctx, from)
}

// Link links two tickets of one repository.
func (r *Router) Link(ctx context.Context, from, to string, kind tracker.LinkKind) error {
	t, err := r.sameRepo(ctx, from, to)
	if err != nil {
		return fmt.Errorf("link %s %s %s: %w", from, kind, to, err)
	}
	return t.Link(ctx, from, to, kind)
}

// Unlink removes a link between two tickets of one repository.
func (r *Router) Unlink(ctx context.Context, from, to string, kind tracker.LinkKind) error {
	t, err := r.sameRepo(ctx, from, to)
	if err != nil {
		return fmt.Errorf("unlink %s %s %s: %w", from, kind, to, err)
	}
	return t.Unlink(ctx, from, to, kind)
}

// SetDescription replaces the ticket's body in its key's repository.
func (r *Router) SetDescription(ctx context.Context, key, desc string) error {
	t, err := r.forKey(ctx, key)
	if err != nil {
		return fmt.Errorf("set the description of %s: %w", key, err)
	}
	return t.SetDescription(ctx, key, desc)
}

// EditCriteria edits the ticket's criteria in its key's repository.
func (r *Router) EditCriteria(ctx context.Context, key string, e tracker.CriteriaEdit) error {
	t, err := r.forKey(ctx, key)
	if err != nil {
		return fmt.Errorf("edit %s's criteria: %w", key, err)
	}
	return t.EditCriteria(ctx, key, e)
}

// EditRequirements edits the ticket's requirements in its key's repository.
func (r *Router) EditRequirements(ctx context.Context, key string, e tracker.RequirementsEdit) error {
	t, err := r.forKey(ctx, key)
	if err != nil {
		return fmt.Errorf("edit %s's requirements: %w", key, err)
	}
	return t.EditRequirements(ctx, key, e)
}

// FindQuestion looks in q.Team's repository.
func (r *Router) FindQuestion(ctx context.Context, q tracker.Query, marker string) (tracker.Ticket, error) {
	t, err := r.forPrefix(ctx, q.Team)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("find question %s: %w", marker, err)
	}
	return t.FindQuestion(ctx, q, marker)
}

// Statuses lists the workflow every repository shares; a team names its
// repository, which must be one the router knows.
func (r *Router) Statuses(ctx context.Context, team string) ([]string, error) {
	if team != "" {
		t, err := r.forPrefix(ctx, team)
		if err != nil {
			return nil, fmt.Errorf("list statuses: %w", err)
		}
		return t.Statuses(ctx, team)
	}
	return r.base.names(), nil
}
