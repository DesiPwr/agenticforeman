package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// machineName is a name a machine may take: it is a path segment of its
// routes.
var machineName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// reservedNames are the /workers/... routes a machine's name would hide.
var reservedNames = []string{"me", "link", "links", "join", "refusals", "resources"}

// JoinHello proves the conductor on the machine's nonce, if the code is a
// live link's, and says what the machine may offer.
func (s *Service) JoinHello(ctx context.Context, req workerjoin.HelloRequest, from string) (workerjoin.Hello, error) {
	if strings.TrimSpace(req.Nonce) == "" {
		return workerjoin.Hello{}, fmt.Errorf("a nonce is required: %w", api.ErrInvalid)
	}
	if _, err := s.liveLink(ctx, req.Code); err != nil {
		s.refuse(ctx, from, "join hello", err.Error())
		return workerjoin.Hello{}, err
	}
	c, err := s.conductor(ctx)
	if err != nil {
		return workerjoin.Hello{}, err
	}
	return workerjoin.Hello{PublicKey: s.cfg.Identity.PublicKey(), Signature: s.cfg.Identity.Sign(req.Nonce),
		Version: s.cfg.Version, Servers: c.Servers, Repos: c.Repos}, nil
}

// Join keeps a machine's join request, by a live link, which it uses up,
// with afm's recommendation. The machine waits, asked, for the operator.
func (s *Service) Join(ctx context.Context, sub workerjoin.Submission, from string) (workerjoin.Asked, error) {
	req, err := sub.JoinRequest()
	if err != nil {
		err = fmt.Errorf("read the join request: %w: %w", err, api.ErrInvalid)
		s.refuse(ctx, from, "join", err.Error())
		return workerjoin.Asked{}, err
	}
	who := req.Name + " from " + from
	asked, err := s.join(ctx, sub, req)
	if err != nil {
		s.refuse(ctx, who, "join", err.Error())
	}
	return asked, err
}

func (s *Service) join(ctx context.Context, sub workerjoin.Submission, req *workerproto.JoinRequest) (workerjoin.Asked, error) {
	if err := checkRequest(req); err != nil {
		return workerjoin.Asked{}, err
	}
	if _, err := workerjoin.PublicFingerprint(sub.SealTo); err != nil {
		return workerjoin.Asked{}, fmt.Errorf("the request names no key to seal its API key to: %w", api.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	link, err := s.liveLink(ctx, sub.Code)
	if err != nil {
		return workerjoin.Asked{}, err
	}
	if _, err := s.cfg.Store.MachineByName(ctx, req.Name); err == nil {
		return workerjoin.Asked{}, fmt.Errorf("a machine named %s is known already; join under another name (--name): %w", req.Name, api.ErrConflict)
	} else if !errors.Is(err, store.ErrNotFound) {
		return workerjoin.Asked{}, err //nolint:wrapcheck // the store says what it was doing
	}
	c, err := s.conductor(ctx)
	if err != nil {
		return workerjoin.Asked{}, err
	}
	rec := workerjoin.Recommend(sub.Facts, offerOf(req), c)
	if err := s.cfg.Store.UseJoinLink(ctx, link.ID, req.Name); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return workerjoin.Asked{}, fmt.Errorf("this join link was used already; ask the conductor's operator for a new one: %w", api.ErrConflict)
		}
		return workerjoin.Asked{}, err //nolint:wrapcheck // as above
	}
	return s.keepRequest(ctx, sub, req, rec)
}

func (s *Service) keepRequest(ctx context.Context, sub workerjoin.Submission, req *workerproto.JoinRequest, rec workerjoin.Recommendation) (workerjoin.Asked, error) {
	m, err := s.cfg.Store.CreateMachine(ctx, store.Machine{
		Name: req.Name, Owner: req.Owner, Fingerprint: req.Fingerprint, State: store.MachineAsked, Servers: []string{},
		SlotsOffered: req.Slots, ReposOffered: req.Repos, ReposAllowed: []string{}, HoursOffered: req.Hours,
		AFMVersion: req.AFMVersion, PackVersion: req.PackVersion, Addresses: req.Addresses,
	})
	if err != nil {
		return workerjoin.Asked{}, err //nolint:wrapcheck // the store says what it was doing
	}
	id, err := workerjoin.NewSecret()
	if err != nil {
		return workerjoin.Asked{}, err //nolint:wrapcheck // it says what it made
	}
	facts, _ := json.Marshal(sub.Facts) //nolint:errchkjson // plain figures always marshal
	recommended, _ := json.Marshal(rec) //nolint:errchkjson // as above
	if _, err := s.cfg.Store.AddMachineJoin(ctx, store.MachineJoin{MachineID: m.ID, RequestID: id, PublicKey: sub.SealTo,
		Request: string(sub.Request), Facts: string(facts), Recommendation: string(recommended)}); err != nil {
		return workerjoin.Asked{}, err //nolint:wrapcheck // as above
	}
	detail := fmt.Sprintf("offers %s, servers %s, repos %s, hours %q", slots(req.Slots), list(req.Servers), list(req.Repos), req.Hours)
	if err := s.record(ctx, m.ID, cmpOr(req.Owner, req.Name), "asked to join", detail); err != nil {
		return workerjoin.Asked{}, err
	}
	return workerjoin.Asked{RequestID: id, State: workerjoin.StateAsked}, nil
}

// checkRequest refuses a request a machine could not join with.
func checkRequest(req *workerproto.JoinRequest) error {
	switch {
	case !machineName.MatchString(req.Name):
		return fmt.Errorf("machine name %q: use letters, digits, dot, dash or underscore, up to 63: %w", req.Name, api.ErrInvalid)
	case slices.Contains(reservedNames, strings.ToLower(req.Name)):
		return fmt.Errorf("machine name %q is one of afm's own routes; join under another name: %w", req.Name, api.ErrInvalid)
	case req.Slots < 0:
		return fmt.Errorf("%d slots: %w", req.Slots, api.ErrInvalid)
	}
	fp, err := workerjoin.PublicFingerprint(req.PublicKey)
	if err != nil || fp != req.Fingerprint {
		return fmt.Errorf("the request's key and fingerprint do not match: %w", api.ErrInvalid)
	}
	// Hours are read now, so approving and changing can check they never
	// widen.
	if err := workerjoin.CheckHours(req.Hours); err != nil {
		return fmt.Errorf("%w; write them such as Mon-Fri 09:00-18:00, or leave them out for any time: %w", err, api.ErrInvalid)
	}
	return nil
}

func offerOf(req *workerproto.JoinRequest) workerjoin.Offer {
	return workerjoin.Offer{Servers: req.Servers, Slots: req.Slots, Repos: req.Repos}
}

// JoinAnswer is where a join request stands; once approved it carries the
// approval and the machine's key sealed to it.
func (s *Service) JoinAnswer(ctx context.Context, requestID string) (workerjoin.Answer, error) {
	// Under the decisions' lock, so an answer never reads a machine approved
	// or declined before the decision's who and why are recorded.
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.cfg.Store.MachineJoinByRequest(ctx, requestID)
	if err != nil {
		return workerjoin.Answer{}, storeErr(err)
	}
	m, err := s.cfg.Store.GetMachine(ctx, j.MachineID)
	if err != nil {
		return workerjoin.Answer{}, storeErr(err)
	}
	switch m.State {
	case store.MachineAsked:
		return workerjoin.Answer{State: workerjoin.StateAsked}, nil
	case store.MachineDeclined, store.MachineRemoved:
		why, err := s.lastWhy(ctx, m.ID)
		return workerjoin.Answer{State: workerjoin.StateDeclined, Why: why}, err
	}
	approval, err := s.approvalOf(ctx, m)
	if err != nil {
		return workerjoin.Answer{}, err
	}
	return workerjoin.Answer{State: workerjoin.StateApproved, Approval: approval, SealedKey: j.SealedKey}, nil
}

// approvalOf is m's approval as the protocol sends it.
func (s *Service) approvalOf(ctx context.Context, m store.Machine) (json.RawMessage, error) {
	by, err := s.lastBy(ctx, m.ID, "approved")
	if err != nil {
		return nil, err
	}
	raw, err := workerproto.Encode(&workerproto.Approval{Machine: m.Name, Approved: true, By: by, Slots: m.SlotsAllowed,
		Repos: m.ReposAllowed, Hours: m.HoursAllowed, Why: "approved"})
	if err != nil {
		return nil, err //nolint:wrapcheck // workerproto says what it encoded
	}
	return raw, nil
}

// slots says n slots, or 1 slot.
func slots(n int) string {
	if n == 1 {
		return "1 slot"
	}
	return fmt.Sprintf("%d slots", n)
}

func list(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}

func cmpOr(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}
