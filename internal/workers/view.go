package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
)

// Workers are every machine, by name.
func (s *Service) Workers(ctx context.Context) ([]api.WorkerMachine, error) {
	ms, err := s.cfg.Store.ListMachines(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := make([]api.WorkerMachine, 0, len(ms))
	for _, m := range ms {
		v, err := s.view(ctx, m)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Worker is one machine.
func (s *Service) Worker(ctx context.Context, name string) (api.WorkerMachine, error) {
	m, err := s.machine(ctx, name)
	if err != nil {
		return api.WorkerMachine{}, err
	}
	return s.view(ctx, m)
}

func (s *Service) view(ctx context.Context, m store.Machine) (api.WorkerMachine, error) {
	v := api.WorkerMachine{
		Name: m.Name, Owner: m.Owner, Fingerprint: m.Fingerprint, State: m.State, Servers: orEmpty(m.Servers),
		ServersOffered: []string{}, ServerChoices: []string{}, SlotsOffered: m.SlotsOffered, SlotsAllowed: m.SlotsAllowed,
		ReposOffered: orEmpty(m.ReposOffered), ReposAllowed: orEmpty(m.ReposAllowed),
		HoursOffered: m.HoursOffered, HoursAllowed: m.HoursAllowed, AFMVersion: m.AFMVersion,
		LastSeen: optional(m.LastSeen), CreatedAt: m.CreatedAt, History: []api.WorkerEvent{},
	}
	if err := s.withRequest(ctx, m, &v); err != nil {
		return api.WorkerMachine{}, err
	}
	h, err := s.cfg.Store.ListMachineHistory(ctx, m.ID)
	if err != nil {
		return api.WorkerMachine{}, err //nolint:wrapcheck // the store says what it was doing
	}
	for _, e := range h {
		v.History = append(v.History, api.WorkerEvent{By: e.By, What: e.What, Detail: e.Detail, At: e.At})
	}
	return v, nil
}

// withRequest adds what the machine's join request said: its checks,
// their figures, the servers it offered and afm's recommendation. A
// machine kept without one, as another part may keep, has none.
func (s *Service) withRequest(ctx context.Context, m store.Machine, v *api.WorkerMachine) error {
	j, err := s.cfg.Store.MachineJoinOf(ctx, m.ID)
	if errors.Is(err, store.ErrNotFound) {
		v.Checks = nil
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	req, err := workerjoin.Submission{Request: json.RawMessage(j.Request)}.JoinRequest()
	if err != nil {
		return fmt.Errorf("read %s's join request: %w", m.Name, err)
	}
	v.Checks, v.ServersOffered, v.ServerChoices = req.Checks, orEmpty(req.Servers), orEmpty(req.Servers)
	if slices.Contains(req.Servers, workerjoin.AllServers) {
		v.ServerChoices = []string{}
		if s.cfg.Servers != nil {
			v.ServerChoices = orEmpty(s.cfg.Servers(ctx))
		}
	}
	var f workerjoin.Facts
	var rec workerjoin.Recommendation
	if err := json.Unmarshal([]byte(j.Facts), &f); err != nil {
		return fmt.Errorf("read %s's figures: %w", m.Name, err)
	}
	if err := json.Unmarshal([]byte(j.Recommendation), &rec); err != nil {
		return fmt.Errorf("read %s's recommendation: %w", m.Name, err)
	}
	v.Facts, v.Recommendation = &f, &rec
	return nil
}

// AuthenticateWorker checks a machine's key: it must be the key issued to
// that machine on approval, and the machine approved and not removed.
// Every refusal is recorded. serves says whether it serves this server.
func (s *Service) AuthenticateWorker(ctx context.Context, name, key, what string) (api.WorkerMachine, bool, error) {
	m, err := s.cfg.Store.MachineByName(ctx, name)
	var why string
	switch {
	case errors.Is(err, store.ErrNotFound):
		why = "no machine of that name has joined"
	case err != nil:
		return api.WorkerMachine{}, false, err //nolint:wrapcheck // the store says what it was doing
	case m.State == store.MachineAsked:
		why = "this machine is not approved yet"
	case m.State == store.MachineDeclined:
		why = "this machine was declined"
	case m.State == store.MachineRemoved:
		why = "this machine was removed"
	case !slices.Contains(working, m.State):
		why = "this machine is " + m.State
	case !workerjoin.SecretMatches(key, m.KeyHash):
		why = "this is not the key issued to this machine"
	}
	if why != "" {
		s.refuse(ctx, name, what, why)
		return api.WorkerMachine{}, false, fmt.Errorf("machine %s: %s: %w", name, why, api.ErrUnauthorized)
	}
	v, err := s.view(ctx, m)
	if err != nil {
		return api.WorkerMachine{}, false, err
	}
	return v, m.Serves(s.cfg.Server), nil
}

// RefuseWorker records a refused call by a machine whose key was accepted.
func (s *Service) RefuseWorker(ctx context.Context, name, what, why string) {
	s.refuse(ctx, name, what, why)
}

// WorkerFeed are the machines asking to join, each as a Needs you item
// carrying afm's recommendation: what it proposes and why, and what it
// left out and why.
func (s *Service) WorkerFeed(ctx context.Context) ([]api.FeedItem, error) {
	ms, err := s.cfg.Store.ListMachines(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	var out []api.FeedItem
	for _, m := range ms {
		if m.State != store.MachineAsked {
			continue
		}
		v, err := s.view(ctx, m)
		if err != nil {
			return nil, err
		}
		out = append(out, feedItem(v))
	}
	return out, nil
}

func feedItem(v api.WorkerMachine) api.FeedItem {
	rec := workerjoin.Recommendation{}
	if v.Recommendation != nil {
		rec = *v.Recommendation
	}
	since := v.CreatedAt
	proposal := fmt.Sprintf("%s, servers %s, repos %s", slots(rec.Slots), list(rec.Servers), list(rec.Repos))
	var d strings.Builder
	fmt.Fprintf(&d, "Offered: %s, servers %s, repos %s, hours %q.\n", slots(v.SlotsOffered), list(v.ServersOffered), list(v.ReposOffered), v.HoursOffered)
	fmt.Fprintf(&d, "afm proposes %s.\n", proposal)
	for _, r := range rec.Reasons {
		fmt.Fprintf(&d, "- %s: %s\n", r.What, r.Why)
	}
	for _, l := range rec.LeftOut {
		fmt.Fprintf(&d, "- left out %s %s: %s\n", l.Kind, l.Name, l.Why)
	}
	for _, c := range v.Checks {
		mark := "ok"
		if !c.OK {
			mark = "failed"
		}
		fmt.Fprintf(&d, "- check %s (%s): %s\n", c.Name, mark, c.Detail)
	}
	return api.FeedItem{
		ID: api.InboxMachineJoin + ":" + v.Name, Kind: api.InboxMachineJoin, Machine: v.Name,
		Title:   fmt.Sprintf("Machine %s (%s) asks to join", v.Name, cmpOr(v.Owner, "owner unknown")),
		Why:     "afm proposes " + proposal,
		Since:   &since,
		Details: strings.TrimRight(d.String(), "\n"),
		Options: []api.FeedOption{
			{ID: api.OptionApprove, Label: "Approve", Recommended: true, Why: "as afm proposes: " + proposal, Text: api.TextNone},
			{ID: api.OptionAdjust, Label: "Adjust and approve", Why: "approve with fewer servers, slots or repos than offered", Text: api.TextRequired},
			{ID: api.OptionDecline, Label: "Decline", Why: "the machine is told, and joins only by a new link", Text: api.TextOptional},
		},
	}
}

// TakeWorkerOption approves, adjusts or declines a machine from Needs
// you. Adjust's text is JSON of the servers, slots and repos to approve.
func (s *Service) TakeWorkerOption(ctx context.Context, it api.FeedItem, option, text, by string) (string, error) {
	switch option {
	case api.OptionApprove:
		m, err := s.ApproveWorker(ctx, it.Machine, api.WorkerApprove{By: by})
		return approvedText(m), err
	case api.OptionAdjust:
		var a api.WorkerApprove
		dec := json.NewDecoder(strings.NewReader(text))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&a); err != nil {
			return "", fmt.Errorf("adjust takes JSON of servers, slots and repos: %w: %w", err, api.ErrInvalid)
		}
		a.By = by
		m, err := s.ApproveWorker(ctx, it.Machine, a)
		return approvedText(m), err
	case api.OptionDecline:
		if _, err := s.DeclineWorker(ctx, it.Machine, api.WorkerDecline{Why: text, By: by}); err != nil {
			return "", err
		}
		return "declined machine " + it.Machine, nil
	}
	return "", fmt.Errorf("a machine asking to join takes no option %q: %w", option, api.ErrInvalid)
}

func approvedText(m api.WorkerMachine) string {
	return fmt.Sprintf("approved machine %s: %s, servers %s, repos %s", m.Name, slots(m.SlotsAllowed), list(m.Servers), list(m.ReposAllowed))
}
