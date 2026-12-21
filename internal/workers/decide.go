package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
)

// working are the states of a machine that was approved and not removed:
// it holds a key and may be changed.
var working = []string{store.MachineApproved, store.MachineOnline, store.MachineOffline, store.MachinePaused, store.MachineDraining}

// ApproveWorker approves a machine asking to join, as recommended or
// narrowed, and issues it a key of its own: the conductor keeps the key's
// hash, and seals the key to the machine's own key for it to collect.
func (s *Service) ApproveWorker(ctx context.Context, name string, a api.WorkerApprove) (api.WorkerMachine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, j, err := s.asked(ctx, name)
	if err != nil {
		return api.WorkerMachine{}, err
	}
	offer, rec, err := offerAndRecommendation(j)
	if err != nil {
		return api.WorkerMachine{}, err
	}
	chosen := workerjoin.Offer{Servers: rec.Servers, Slots: rec.Slots, Repos: rec.Repos}
	if a.Servers != nil {
		chosen.Servers = *a.Servers
	}
	if a.Slots != nil {
		chosen.Slots = *a.Slots
	}
	if a.Repos != nil {
		chosen.Repos = *a.Repos
	}
	if err := workerjoin.Narrows(offer, chosen); err != nil {
		return api.WorkerMachine{}, fmt.Errorf("approve %s: %w: %w", name, err, api.ErrInvalid)
	}
	secret, err := workerjoin.NewSecret()
	if err != nil {
		return api.WorkerMachine{}, err //nolint:wrapcheck // it says what it made
	}
	sealed, err := workerjoin.Seal(j.PublicKey, secret)
	if err != nil {
		return api.WorkerMachine{}, err //nolint:wrapcheck // it says what it sealed
	}
	m.State, m.KeyHash = store.MachineApproved, workerjoin.HashSecret(secret)
	m.Servers, m.SlotsAllowed, m.ReposAllowed = orEmpty(chosen.Servers), chosen.Slots, orEmpty(chosen.Repos)
	m.HoursAllowed = m.HoursOffered
	if a.Hours != nil {
		if err := workerjoin.HoursWithin(m.HoursOffered, *a.Hours); err != nil {
			return api.WorkerMachine{}, fmt.Errorf("approve %s: %w: %w", name, err, api.ErrInvalid)
		}
		m.HoursAllowed = *a.Hours
	}
	if err := s.cfg.Store.SetMachineJoinKey(ctx, m.ID, sealed); err != nil {
		return api.WorkerMachine{}, err //nolint:wrapcheck // the store says what it was doing
	}
	if err := s.cfg.Store.UpdateMachine(ctx, m); err != nil {
		return api.WorkerMachine{}, err //nolint:wrapcheck // as above
	}
	if err := s.record(ctx, m.ID, a.By, "approved", allowances(m, offer)); err != nil {
		return api.WorkerMachine{}, err
	}
	return s.Worker(ctx, name)
}

func orEmpty(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// allowances say what m is allowed, and what of offer it was not.
func allowances(m store.Machine, offer workerjoin.Offer) string {
	out := fmt.Sprintf("servers %s, %s, repos %s, hours %q", list(m.Servers), slots(m.SlotsAllowed), list(m.ReposAllowed), m.HoursAllowed)
	var less []string
	if m.SlotsAllowed < offer.Slots {
		less = append(less, fmt.Sprintf("%d of %d slots", m.SlotsAllowed, offer.Slots))
	}
	for _, r := range offer.Repos {
		if !slices.Contains(m.ReposAllowed, r) {
			less = append(less, "repo "+r)
		}
	}
	if !slices.Contains(offer.Servers, workerjoin.AllServers) {
		for _, sv := range offer.Servers {
			if !m.Serves(sv) {
				less = append(less, "server "+sv)
			}
		}
	}
	if len(less) > 0 {
		out += "; not allowed of what it offered: " + list(less)
	}
	return out
}

// DeclineWorker declines a machine asking to join.
func (s *Service) DeclineWorker(ctx context.Context, name string, d api.WorkerDecline) (api.WorkerMachine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, _, err := s.asked(ctx, name)
	if err != nil {
		return api.WorkerMachine{}, err
	}
	m.State = store.MachineDeclined
	if err := s.cfg.Store.UpdateMachine(ctx, m); err != nil {
		return api.WorkerMachine{}, err //nolint:wrapcheck // the store says what it was doing
	}
	if err := s.record(ctx, m.ID, d.By, "declined", d.Why); err != nil {
		return api.WorkerMachine{}, err
	}
	return s.Worker(ctx, name)
}

// ChangeWorker changes an approved machine's servers, slots, repos or
// hours, never beyond what it offered, except that its servers may be any
// of the conductor's when it offered every one.
func (s *Service) ChangeWorker(ctx context.Context, name string, c api.WorkerChange) (api.WorkerMachine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.machine(ctx, name)
	if err != nil {
		return api.WorkerMachine{}, err
	}
	if !slices.Contains(working, m.State) {
		return api.WorkerMachine{}, fmt.Errorf("machine %s is %s; only an approved machine can be changed: %w", name, m.State, api.ErrConflict)
	}
	j, err := s.cfg.Store.MachineJoinOf(ctx, m.ID)
	if err != nil {
		return api.WorkerMachine{}, storeErr(err)
	}
	offer, _, err := offerAndRecommendation(j)
	if err != nil {
		return api.WorkerMachine{}, err
	}
	before := m
	if c.Servers != nil {
		m.Servers = orEmpty(*c.Servers)
	}
	if c.Slots != nil {
		m.SlotsAllowed = *c.Slots
	}
	if c.Repos != nil {
		m.ReposAllowed = orEmpty(*c.Repos)
	}
	if c.Hours != nil {
		if err := workerjoin.HoursWithin(m.HoursOffered, *c.Hours); err != nil {
			return api.WorkerMachine{}, fmt.Errorf("change %s: %w: %w", name, err, api.ErrInvalid)
		}
		m.HoursAllowed = *c.Hours
	}
	if err := workerjoin.Narrows(offer, workerjoin.Offer{Servers: m.Servers, Slots: m.SlotsAllowed, Repos: m.ReposAllowed}); err != nil {
		return api.WorkerMachine{}, fmt.Errorf("change %s: %w: %w", name, err, api.ErrInvalid)
	}
	if err := s.cfg.Store.UpdateMachine(ctx, m); err != nil {
		return api.WorkerMachine{}, err //nolint:wrapcheck // the store says what it was doing
	}
	detail := fmt.Sprintf("from %s to %s", allowances(before, offer), allowances(m, offer))
	if err := s.record(ctx, m.ID, c.By, "changed", detail); err != nil {
		return api.WorkerMachine{}, err
	}
	return s.Worker(ctx, name)
}

// RemoveWorker cuts a machine off at once: its key is refused from its
// next call, and the tickets it holds are taken back for the conductor to
// give out again.
func (s *Service) RemoveWorker(ctx context.Context, name string, r api.WorkerRemove) (api.WorkerMachine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.machine(ctx, name)
	if err != nil {
		return api.WorkerMachine{}, err
	}
	if m.State == store.MachineRemoved {
		return api.WorkerMachine{}, fmt.Errorf("machine %s was removed already: %w", name, api.ErrConflict)
	}
	m.State, m.KeyHash = store.MachineRemoved, ""
	if err := s.cfg.Store.UpdateMachine(ctx, m); err != nil {
		return api.WorkerMachine{}, err //nolint:wrapcheck // the store says what it was doing
	}
	back, err := s.takeBack(ctx, m)
	if err != nil {
		return api.WorkerMachine{}, err
	}
	detail := cmpOr(r.Why, "removed")
	if len(back) > 0 {
		detail += "; tickets taken back: " + list(back)
	}
	if err := s.record(ctx, m.ID, r.By, "removed", detail); err != nil {
		return api.WorkerMachine{}, err
	}
	return s.Worker(ctx, name)
}

// takeBack revokes every live lease m holds, so the conductor holds its
// tickets again, and says which.
func (s *Service) takeBack(ctx context.Context, m store.Machine) ([]string, error) {
	return s.takeBackWhy(ctx, m, "machine "+m.Name+" was removed")
}

// asked is a machine waiting on the operator, with its request.
func (s *Service) asked(ctx context.Context, name string) (store.Machine, store.MachineJoin, error) {
	m, err := s.machine(ctx, name)
	if err != nil {
		return store.Machine{}, store.MachineJoin{}, err
	}
	if m.State != store.MachineAsked {
		return store.Machine{}, store.MachineJoin{}, fmt.Errorf("machine %s is %s, not asking to join: %w", name, m.State, api.ErrConflict)
	}
	j, err := s.cfg.Store.MachineJoinOf(ctx, m.ID)
	if err != nil {
		return store.Machine{}, store.MachineJoin{}, storeErr(err)
	}
	return m, j, nil
}

func (s *Service) machine(ctx context.Context, name string) (store.Machine, error) {
	m, err := s.cfg.Store.MachineByName(ctx, name)
	if err != nil {
		return store.Machine{}, storeErr(err)
	}
	return m, nil
}

// offerAndRecommendation are what the machine offered, as its request
// said, and what afm recommended.
func offerAndRecommendation(j store.MachineJoin) (workerjoin.Offer, workerjoin.Recommendation, error) {
	req, err := workerjoin.Submission{Request: json.RawMessage(j.Request)}.JoinRequest()
	if err != nil {
		return workerjoin.Offer{}, workerjoin.Recommendation{}, fmt.Errorf("read the kept join request: %w", err)
	}
	var rec workerjoin.Recommendation
	if err := json.Unmarshal([]byte(j.Recommendation), &rec); err != nil {
		return workerjoin.Offer{}, workerjoin.Recommendation{}, fmt.Errorf("read the kept recommendation: %w", err)
	}
	return offerOf(req), rec, nil
}

// record keeps one thing done to a machine, by whom.
func (s *Service) record(ctx context.Context, machine int64, by, what, detail string) error {
	if _, err := s.cfg.Store.AddMachineHistory(ctx, store.MachineHistory{MachineID: machine, By: cmpOr(by, "afm"), What: what, Detail: detail}); err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	return nil
}

// lastWhy is the detail of the machine's latest decline or removal.
func (s *Service) lastWhy(ctx context.Context, machine int64) (string, error) {
	h, err := s.cfg.Store.ListMachineHistory(ctx, machine)
	if err != nil {
		return "", err //nolint:wrapcheck // the store says what it was doing
	}
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].What == "declined" || h[i].What == "removed" {
			return cmpOr(h[i].Detail, h[i].What+" by "+h[i].By), nil
		}
	}
	return "", nil
}

// lastBy is who last did what to the machine.
func (s *Service) lastBy(ctx context.Context, machine int64, what string) (string, error) {
	h, err := s.cfg.Store.ListMachineHistory(ctx, machine)
	if err != nil {
		return "", err //nolint:wrapcheck // the store says what it was doing
	}
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].What == what {
			return h[i].By, nil
		}
	}
	return "", nil
}
