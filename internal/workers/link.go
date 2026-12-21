package workers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
)

// JoinLink is the latest link and its state.
func (s *Service) JoinLink(ctx context.Context) (api.JoinLinkView, error) {
	set, err := s.cfg.Store.WorkerSettings(ctx)
	if err != nil {
		return api.JoinLinkView{}, err //nolint:wrapcheck // the store says what it was doing
	}
	v := api.JoinLinkView{State: api.LinkNone, Fingerprint: s.cfg.Identity.Fingerprint(), Addresses: s.cfg.Addresses, Hours: set.LinkHours}
	l, err := s.cfg.Store.LatestJoinLink(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return v, nil
	}
	if err != nil {
		return api.JoinLinkView{}, err //nolint:wrapcheck // as above
	}
	v.State = s.linkState(l)
	v.MadeBy, v.MadeAt, v.ExpiresAt = l.MadeBy, &l.MadeAt, &l.ExpiresAt
	v.UsedBy, v.UsedAt = l.UsedBy, optional(l.UsedAt)
	v.OffBy, v.OffAt = l.OffBy, optional(l.OffAt)
	if v.State == api.LinkOn {
		v.Link = workerjoin.Link{Addresses: s.cfg.Addresses, Code: l.Code, Fingerprint: s.cfg.Identity.Fingerprint()}.String()
	}
	return v, nil
}

func optional(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (s *Service) linkState(l store.JoinLink) string {
	switch {
	case !l.UsedAt.IsZero():
		return api.LinkUsed
	case !l.OffAt.IsZero():
		return api.LinkOff
	case !s.now().Before(l.ExpiresAt):
		return api.LinkExpired
	}
	return api.LinkOn
}

// MakeJoinLink makes a new link, which turns the last one off.
func (s *Service) MakeJoinLink(ctx context.Context, by string) (api.JoinLinkView, error) {
	// The API listens on loopback alone, so without the workers port no
	// other machine could reach the conductor the link names.
	if len(s.cfg.Addresses) == 0 {
		return api.JoinLinkView{}, fmt.Errorf("this server does not listen for worker machines, so no machine could reach it to join; "+
			"restart afm serve with --workers-addr, such as --workers-addr :7443: %w", api.ErrConflict)
	}
	set, err := s.cfg.Store.WorkerSettings(ctx)
	if err != nil {
		return api.JoinLinkView{}, err //nolint:wrapcheck // the store says what it was doing
	}
	code, err := workerjoin.NewSecret()
	if err != nil {
		return api.JoinLinkView{}, err //nolint:wrapcheck // it says what it made
	}
	if _, err := s.cfg.Store.MakeJoinLink(ctx, code, by, time.Duration(set.LinkHours)*time.Hour); err != nil {
		return api.JoinLinkView{}, err //nolint:wrapcheck // as above
	}
	return s.JoinLink(ctx)
}

// TurnOffJoinLink turns the live link off; with none on it says so.
func (s *Service) TurnOffJoinLink(ctx context.Context, by string) (api.JoinLinkView, error) {
	if err := s.cfg.Store.TurnOffJoinLink(ctx, by); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return api.JoinLinkView{}, fmt.Errorf("no join link is on: %w", api.ErrConflict)
		}
		return api.JoinLinkView{}, err //nolint:wrapcheck // the store says what it was doing
	}
	return s.JoinLink(ctx)
}

// SetJoinLinkHours sets how long new links last; the live one keeps its
// own expiry.
func (s *Service) SetJoinLinkHours(ctx context.Context, hours int, _ string) (api.JoinLinkView, error) {
	if hours < 1 || hours > 24*30 {
		return api.JoinLinkView{}, fmt.Errorf("a join link lasts 1 to %d hours, not %d: %w", 24*30, hours, api.ErrInvalid)
	}
	if err := s.cfg.Store.SetWorkerSettings(ctx, store.WorkerSettings{LinkHours: hours}); err != nil {
		return api.JoinLinkView{}, err //nolint:wrapcheck // the store says what it was doing
	}
	return s.JoinLink(ctx)
}

// liveLink is the link with code if it can be joined by now, or an error
// saying why not, in words for the machine's owner.
func (s *Service) liveLink(ctx context.Context, code string) (store.JoinLink, error) {
	l, err := s.cfg.Store.JoinLinkByCode(ctx, code)
	if errors.Is(err, store.ErrNotFound) {
		return store.JoinLink{}, fmt.Errorf("this join link is not one this conductor made; ask its operator for a new one: %w", api.ErrNotFound)
	}
	if err != nil {
		return store.JoinLink{}, err //nolint:wrapcheck // the store says what it was doing
	}
	switch s.linkState(l) {
	case api.LinkUsed:
		return store.JoinLink{}, fmt.Errorf("this join link was used already, by %s; ask the conductor's operator for a new one: %w", l.UsedBy, api.ErrConflict)
	case api.LinkOff:
		return store.JoinLink{}, fmt.Errorf("this join link was turned off; ask the conductor's operator for a new one: %w", api.ErrConflict)
	case api.LinkExpired:
		return store.JoinLink{}, fmt.Errorf("this join link expired at %s; ask the conductor's operator for a new one: %w",
			l.ExpiresAt.Format(time.RFC3339), api.ErrConflict)
	}
	return l, nil
}
