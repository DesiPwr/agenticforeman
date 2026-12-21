package hub

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

type surfaceArgs struct {
	Surface string `json:"surface"`
}

type contractOut struct {
	Surface  string    `json:"surface"`
	Version  int       `json:"version"`
	Author   string    `json:"author"`
	Text     string    `json:"text"`
	FrozenAt time.Time `json:"frozen_at"`
}

// ref is how the store is told the surface an agent names: a name alone is
// its ticket's repo's surface when that repo has one, and otherwise the
// store finds the one repo that has it (a web builder reads the backend's
// API contract by name). A repo:name is passed as it is.
func (s *Server) ref(ctx context.Context, name string) (string, error) {
	if s.id.Ticket == "" || strings.Contains(name, ":") {
		return name, nil
	}
	repo, err := s.st.TicketRepo(ctx, s.id.RunID, s.id.Ticket)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	surfaces, err := s.st.ListSurfaces(ctx, s.id.RunID)
	if err != nil {
		return "", err //nolint:wrapcheck // as above
	}
	if slices.ContainsFunc(surfaces, func(sf store.Surface) bool { return sf.Repo == repo && sf.Name == name }) {
		return store.SurfaceRef(repo, name), nil
	}
	return name, nil
}

func contractGet(ctx context.Context, s *Server, a surfaceArgs) (any, error) {
	if err := need("surface", a.Surface); err != nil {
		return nil, err
	}
	ref, err := s.ref(ctx, a.Surface)
	if err != nil {
		return nil, err
	}
	cv, err := s.st.FrozenContract(ctx, s.id.RunID, ref)
	if err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	return contractOut{Surface: cv.Surface, Version: cv.Version, Author: cv.Author, Text: cv.Body, FrozenAt: cv.FrozenAt}, nil
}

type proposeArgs struct {
	Surface string `json:"surface"`
	Text    string `json:"text"`
}

type versionOut struct {
	Surface string `json:"surface"`
	Version int    `json:"version"`
}

func contractPropose(ctx context.Context, s *Server, a proposeArgs) (any, error) {
	if err := need("surface", a.Surface, "text", a.Text); err != nil {
		return nil, err
	}
	ref, err := s.ref(ctx, a.Surface)
	if err != nil {
		return nil, err
	}
	if err := s.ownsContract(ctx, ref); err != nil {
		return nil, err
	}
	cv, err := s.st.ProposeContract(ctx, s.id.RunID, ref, s.id.Agent, a.Text)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return versionOut{Surface: cv.Surface, Version: cv.Version}, nil
}

// ownsContract refuses a proposal from a ticket built outside the surface's
// repo. A contract is its producer's repo's, and its file lives there: a
// consumer in another repo reads it but never writes it. An agent with no
// ticket, the architect, may propose any.
func (s *Server) ownsContract(ctx context.Context, ref string) error {
	if s.id.Ticket == "" {
		return nil
	}
	own, err := s.st.TicketRepo(ctx, s.id.RunID, s.id.Ticket)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	repo, err := s.st.SurfaceRepo(ctx, s.id.RunID, ref)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	if repo != own {
		return fmt.Errorf("%s is a surface of %s and %s is built in %s: only a ticket in %s proposes its contract; read it with contract_get",
			ref, repo, s.id.Ticket, own, repo)
	}
	return nil
}

type freezeArgs struct {
	Surface string `json:"surface"`
	Version int64  `json:"version"`
}

type frozenOut struct {
	Surface string   `json:"surface"`
	Version int      `json:"version"`
	Paused  []string `json:"paused,omitempty"`
}

// contractFreeze freezes a version. Freezing a newer version over a frozen
// one pauses every consumer of the surface with the difference, so none goes
// on building against the old one (docs/design.md, Changing a frozen
// contract). The freeze and the pauses are written together, so a failed
// pause leaves the old version frozen and a retry pauses every consumer.
func contractFreeze(ctx context.Context, s *Server, a freezeArgs) (any, error) {
	if err := need("surface", a.Surface); err != nil {
		return nil, err
	}
	if err := needID("version", a.Version); err != nil {
		return nil, err
	}
	ref, err := s.ref(ctx, a.Surface)
	if err != nil {
		return nil, err
	}
	old, err := s.st.FrozenContract(ctx, s.id.RunID, ref)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err //nolint:wrapcheck // as above
	}
	out := frozenOut{Surface: a.Surface, Version: int(a.Version)}
	if old.Version == out.Version {
		// Older code froze first and paused after, so a failure could leave
		// this version frozen with consumers never paused: pause the rest.
		if old, err = s.st.PreviousFrozen(ctx, s.id.RunID, ref, out.Version); errors.Is(err, store.ErrNotFound) {
			return out, nil
		} else if err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
	}
	if old.Version == 0 || old.Version > out.Version {
		// Nothing to change from, or the store refuses an older version.
		return out, s.st.FreezeContract(ctx, s.id.RunID, ref, out.Version) //nolint:wrapcheck // as above
	}
	if out.Paused, err = s.freezeOver(ctx, old, out.Version); err != nil {
		return nil, err
	}
	return out, nil
}

// consumerPauses builds, for every consumer of old's surface, a blocking
// message with the old-to-new difference, which holds it at its next tool
// call until it acknowledges. shown is the surface as the run shows it, for
// the pauses' events.
func (s *Server) consumerPauses(ctx context.Context, old store.ContractVersion, version int, shown string) ([]store.PauseSend, error) {
	ref := store.SurfaceRef(old.Repo, old.Surface)
	versions, err := s.st.ListContractVersions(ctx, s.id.RunID, ref)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	i := slices.IndexFunc(versions, func(v store.ContractVersion) bool { return v.Version == version })
	if i < 0 {
		return nil, fmt.Errorf("contract %s v%d: %w", old.Surface, version, store.ErrNotFound)
	}
	consumers, err := s.st.ConsumersOf(ctx, s.id.RunID, ref)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return s.pausesFor(consumers, old, versions[i], shown), nil
}

// pausesFor builds each consumer's pause from old to cur, with the
// contract_paused event the store records with it. It reads nothing, so it
// can run inside a store transaction.
func (s *Server) pausesFor(consumers []string, old, cur store.ContractVersion, shown string) []store.PauseSend {
	body := changeText(old, cur)
	pauses := make([]store.PauseSend, 0, len(consumers))
	for _, ticket := range consumers {
		pauses = append(pauses, store.PauseSend{
			Pause:   store.Pause{RunID: s.id.RunID, TicketKey: ticket, Repo: cur.Repo, Surface: cur.Surface, FromVersion: old.Version, ToVersion: cur.Version},
			Message: store.Message{RunID: s.id.RunID, From: s.id.Agent, To: BuilderName(ticket), Kind: store.KindBlocking, Body: body},
			Event:   s.event(EventContractPaused, ticket, pausedEvent{Surface: shown, FromVersion: old.Version, ToVersion: cur.Version}),
		})
	}
	return pauses
}

func changeText(old, cur store.ContractVersion) string {
	return fmt.Sprintf("The contract for %s changed from v%d to v%d. You are paused until you acknowledge this message. "+
		"Adapt your work to v%d (read it with contract_get), or report that you cannot. The difference (- v%d, + v%d):\n%s",
		cur.Surface, old.Version, cur.Version, cur.Version, old.Version, cur.Version, diffLines(old.Body, cur.Body))
}

type refuseArgs struct {
	Surface string `json:"surface"`
	Version int64  `json:"version"`
	Reason  string `json:"reason"`
}

type refusedOut struct {
	Surface string `json:"surface"`
	Version int    `json:"version"`
	Refused bool   `json:"refused"`
}

// contractRefuse refuses a proposed version, so the proposal does not wait
// for a decision. The reason is what its author acts on.
func contractRefuse(ctx context.Context, s *Server, a refuseArgs) (any, error) {
	if err := need("surface", a.Surface, "reason", a.Reason); err != nil {
		return nil, err
	}
	if err := needID("version", a.Version); err != nil {
		return nil, err
	}
	ref, err := s.ref(ctx, a.Surface)
	if err != nil {
		return nil, err
	}
	if err := s.st.RefuseContract(ctx, s.id.RunID, ref, int(a.Version), a.Reason); err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	return refusedOut{Surface: a.Surface, Version: int(a.Version), Refused: true}, nil
}

type decideArgs struct {
	Question string   `json:"question"`
	Answer   string   `json:"answer"`
	Reason   string   `json:"reason"`
	Tickets  []string `json:"tickets"`
}

type decisionOut struct {
	ID int64 `json:"id"`
}

func decide(ctx context.Context, s *Server, a decideArgs) (any, error) {
	if err := need("question", a.Question, "answer", a.Answer); err != nil {
		return nil, err
	}
	tickets := a.Tickets
	if tickets == nil {
		tickets = []string{}
	}
	d, err := s.st.RecordDecision(ctx, store.Decision{RunID: s.id.RunID, Question: a.Question, Answer: a.Answer, Reason: a.Reason, Tickets: tickets})
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return decisionOut{ID: d.ID}, nil
}
