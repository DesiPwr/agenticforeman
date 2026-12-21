package hub

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

type claimArgs struct {
	Surface string `json:"surface"`
	Reason  string `json:"reason"`
}

// LeaseWaiting is the state a grant reports for a claim kept waiting for
// the ticket that holds its surface alone. The store keeps the lease
// requested, with the wait as an event, until the conductor grants it.
const LeaseWaiting = "waiting"

type leaseOut struct {
	Request   int64  `json:"request"`
	Surface   string `json:"surface"`
	State     string `json:"state"`
	Holder    string `json:"holder,omitempty"`
	Migration string `json:"migration,omitempty"`
}

// needTicket refuses a lease call from an agent with no ticket: a lease is a
// ticket's right to edit, so there is nothing to hold it by.
func (s *Server) needTicket() error {
	if s.id.Ticket == "" {
		return errors.New("leases are held by a ticket, and this agent has none")
	}
	return nil
}

func claim(ctx context.Context, s *Server, a claimArgs) (any, error) {
	if err := s.needTicket(); err != nil {
		return nil, err
	}
	if err := need("surface", a.Surface); err != nil {
		return nil, err
	}
	l, err := s.st.RequestLease(ctx, store.Lease{RunID: s.id.RunID, Surface: a.Surface, TicketKey: s.id.Ticket, Reason: a.Reason})
	if err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	return leaseOut{Request: l.ID, Surface: l.Surface, State: l.State}, nil
}

func release(ctx context.Context, s *Server, a surfaceArgs) (any, error) {
	if err := s.needTicket(); err != nil {
		return nil, err
	}
	if err := need("surface", a.Surface); err != nil {
		return nil, err
	}
	repo, err := s.st.TicketRepo(ctx, s.id.RunID, s.id.Ticket)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	// A ticket's leases are all in its repo, which the agent may name or not.
	name := strings.TrimPrefix(a.Surface, store.SurfaceRef(repo, ""))
	leases, err := s.st.ListLeases(ctx, s.id.RunID)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	i := slices.IndexFunc(leases, func(l store.Lease) bool {
		return l.Repo == repo && l.Surface == name && l.TicketKey == s.id.Ticket && l.State == store.LeaseGranted
	})
	if i < 0 {
		return nil, fmt.Errorf("%s has no granted lease on %s", s.id.Ticket, a.Surface)
	}
	if err := s.st.SetLeaseState(ctx, s.id.RunID, leases[i].ID, store.LeaseReleased, leases[i].Reason); err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return leaseOut{Request: leases[i].ID, Surface: a.Surface, State: store.LeaseReleased}, nil
}

type grantArgs struct {
	Request   int64  `json:"request"`
	Yes       *bool  `json:"yes"`
	Reason    string `json:"reason"`
	Migration string `json:"migration"`
}

// grant decides a requested lease. Only the role that owns the surface may:
// the DB agent for surfaces it owns, the architect for the rest. A grant on
// a DB-owned surface gives the ticket a migration id, which the store keeps
// to one ticket per run.
func grant(ctx context.Context, s *Server, a grantArgs) (any, error) {
	l, sf, leases, err := decidable(ctx, s, a)
	if err != nil {
		return nil, err
	}
	state := store.LeaseRefused
	if *a.Yes {
		state = store.LeaseGranted
		if sf.Owner == RoleDB {
			if err := oneHolder(sf, leases, l.TicketKey); err != nil {
				return nil, err
			}
			return grantMigration(ctx, s, l, a)
		}
		if holder := otherHolder(sf, leases, l.TicketKey); holder != "" {
			return wait(ctx, s, l, holder, a.Reason, leases)
		}
	}
	if err := s.st.SetLeaseState(ctx, s.id.RunID, l.ID, state, a.Reason); err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return leaseOut{Request: l.ID, Surface: l.Surface, State: state}, nil
}

// decidable returns the requested lease a grant call decides, its surface
// and the run's leases, or why the caller may not decide it as asked.
func decidable(ctx context.Context, s *Server, a grantArgs) (store.Lease, store.Surface, []store.Lease, error) {
	if err := needID("request", a.Request); err != nil {
		return store.Lease{}, store.Surface{}, nil, err
	}
	if a.Yes == nil {
		return store.Lease{}, store.Surface{}, nil, errors.New("argument yes is required")
	}
	leases, err := s.st.ListLeases(ctx, s.id.RunID)
	if err != nil {
		return store.Lease{}, store.Surface{}, nil, err //nolint:wrapcheck // as above
	}
	i := slices.IndexFunc(leases, func(l store.Lease) bool { return l.ID == a.Request })
	if i < 0 {
		return store.Lease{}, store.Surface{}, nil, fmt.Errorf("lease request %d: %w", a.Request, store.ErrNotFound)
	}
	l := leases[i]
	sf, err := s.ownedSurface(ctx, l.Repo, l.Surface)
	if err != nil {
		return store.Lease{}, store.Surface{}, nil, err
	}
	if l.State != store.LeaseRequested {
		return store.Lease{}, store.Surface{}, nil, fmt.Errorf("lease request %d is %s, not requested", l.ID, l.State)
	}
	if err := namesOpenGrants(a.Reason, l.ID, leases); err != nil {
		return store.Lease{}, store.Surface{}, nil, err
	}
	return l, sf, leases, nil
}

// grantMigration grants a lease on a DB-owned surface with the migration id
// the DB agent allocated. An id another ticket has is refused, so the agent
// picks the next free one.
func grantMigration(ctx context.Context, s *Server, l store.Lease, a grantArgs) (any, error) {
	if err := need("migration", a.Migration); err != nil {
		return nil, fmt.Errorf("%w: granting %s gives the ticket its migration id", err, l.Surface)
	}
	err := s.st.GrantMigration(ctx, s.id.RunID, l.ID, a.Migration, a.Reason)
	if errors.Is(err, store.ErrMigrationTaken) {
		return nil, fmt.Errorf("%w; pick the next free id", err)
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return leaseOut{Request: l.ID, Surface: l.Surface, State: store.LeaseGranted, Migration: a.Migration}, nil
}

// requestRef is a request or lease named in a ruling's reason.
var requestRef = regexp.MustCompile(`(?i)\b(?:request|lease)\s+#?(\d+)\b`)

// namesOpenGrants refuses a reason that names a request other than the one
// decided and not granted in this run. Otherwise the DB agent could refuse
// a ticket as already holding an earlier run's grant, which the edit hook
// rightly does not honour, so the builder could do nothing.
func namesOpenGrants(reason string, decided int64, leases []store.Lease) error {
	for _, m := range requestRef.FindAllStringSubmatch(reason, -1) {
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || id == decided {
			continue
		}
		if !slices.ContainsFunc(leases, func(l store.Lease) bool { return l.ID == id && l.State == store.LeaseGranted }) {
			return fmt.Errorf("the reason names request %d, which is not a grant open in this run: "+
				"name only a request granted in this run (a lease carried from an earlier run has a new request here)", id)
		}
	}
	return nil
}

// oneHolder refuses a second ticket's lease on a design-coupled surface:
// only additive surfaces (new routes in one router) allow several holders.
func oneHolder(sf store.Surface, leases []store.Lease, ticket string) error {
	if holder := otherHolder(sf, leases, ticket); holder != "" {
		return fmt.Errorf("%s is held by %s and allows one holder at a time: refuse this request or wait for a release", sf.Name, holder)
	}
	return nil
}

// otherHolder is the ticket other than ticket holding a surface that allows
// one holder at a time, or "" when the surface is free to grant.
func otherHolder(sf store.Surface, leases []store.Lease, ticket string) string {
	if sf.Additive {
		return ""
	}
	i := slices.IndexFunc(leases, func(l store.Lease) bool {
		return l.Repo == sf.Repo && l.Surface == sf.Name && l.State == store.LeaseGranted && l.TicketKey != ticket
	})
	if i < 0 {
		return ""
	}
	return leases[i].TicketKey
}

// wait keeps a claim the architect would grant waiting for the ticket that
// holds its surface alone: the conductor grants it once the holder lets go
// and resumes the claimant's builder (docs/design.md, Claims during a run).
// A wait that would close a cycle is refused, as neither would be granted.
func wait(ctx context.Context, s *Server, l store.Lease, holder, reason string, leases []store.Lease) (any, error) {
	waits, err := s.st.WaitingLeases(ctx, s.id.RunID)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	if waitsOn(holder, l.TicketKey, waits, leases) {
		return nil, fmt.Errorf("%s is held by %s, which waits for a surface %s holds: refuse this request and split the work",
			l.Surface, holder, l.TicketKey)
	}
	if err := s.st.WaitLease(ctx, s.id.RunID, l.ID, holder, reason); err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return leaseOut{Request: l.ID, Surface: l.Surface, State: LeaseWaiting, Holder: holder}, nil
}

// waitsOn reports whether from waits, directly or through other waiting
// tickets, for a surface ticket holds.
func waitsOn(from, ticket string, waits []store.LeaseWait, leases []store.Lease) bool {
	seen := map[string]bool{}
	next := []string{from}
	for len(next) > 0 {
		t := next[0]
		next = next[1:]
		if seen[t] {
			continue
		}
		seen[t] = true
		holders := waitedOn(t, waits, leases)
		if slices.Contains(holders, ticket) {
			return true
		}
		next = append(next, holders...)
	}
	return false
}

// waitedOn are the tickets holding a surface ticket waits for.
func waitedOn(ticket string, waits []store.LeaseWait, leases []store.Lease) []string {
	var out []string
	for _, w := range waits {
		if w.Ticket != ticket {
			continue
		}
		for _, h := range leases {
			if h.Repo == w.Repo && h.Surface == w.Surface && h.State == store.LeaseGranted && h.TicketKey != ticket {
				out = append(out, h.TicketKey)
			}
		}
	}
	return out
}

// ownedSurface returns repo's surface name if the caller's role grants its
// leases.
func (s *Server) ownedSurface(ctx context.Context, repo, name string) (store.Surface, error) {
	surfaces, err := s.st.ListSurfaces(ctx, s.id.RunID)
	if err != nil {
		return store.Surface{}, err //nolint:wrapcheck // as above
	}
	i := slices.IndexFunc(surfaces, func(sf store.Surface) bool { return sf.Repo == repo && sf.Name == name })
	if i < 0 {
		return store.Surface{}, fmt.Errorf("surface %s: %w", name, store.ErrNotFound)
	}
	owner := cmp.Or(surfaces[i].Owner, RoleArchitect)
	if owner != s.id.Role {
		return store.Surface{}, fmt.Errorf("%w: leases on %s are granted by the %s role", errRefused, name, owner)
	}
	return surfaces[i], nil
}
