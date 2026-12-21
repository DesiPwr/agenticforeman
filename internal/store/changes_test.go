package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestContractChangeRequests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	other := mustCreateRun(t, s)

	first, err := s.RequestContractChange(ctx, ContractChange{RunID: run.ID, Surface: "api", TicketKey: "DEV-2",
		Agent: "builder-DEV-2", FromVersion: 1, Change: "add a limit", Reason: "lists are long"})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == 0 || first.State != ChangeRequested || first.CreatedAt.IsZero() {
		t.Errorf("RequestContractChange = %+v, want an id, state requested and a time", first)
	}
	second, err := s.RequestContractChange(ctx, ContractChange{RunID: run.ID, Surface: "api", TicketKey: "DEV-3",
		FromVersion: 1, Change: "rename", Reason: "clarity"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestContractChange(ctx, ContractChange{RunID: run.ID, Surface: "api", TicketKey: "DEV-3"}); err == nil {
		t.Error("a request with no change or reason was stored, want an error")
	}
	checkPending(t, s, run.ID, first.ID, second.ID)
	checkDecisions(t, s, run.ID, other.ID, first.ID, second.ID)
	checkPending(t, s, run.ID, second.ID)
}

// checkPending checks the run's pending requests are ids, oldest first.
func checkPending(t *testing.T, s *Store, runID int64, ids ...int64) {
	t.Helper()
	pending, err := s.PendingContractChanges(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]int64, len(pending))
	for i, c := range pending {
		got[i] = c.ID
	}
	if len(got) != len(ids) {
		t.Fatalf("PendingContractChanges = %v, want %v", got, ids)
	}
	for i := range ids {
		if got[i] != ids[i] {
			t.Errorf("PendingContractChanges = %v, want %v", got, ids)
		}
	}
}

// checkDecisions accepts first and checks that bad decisions are refused.
func checkDecisions(t *testing.T, s *Store, runID, otherRun, first, second int64) {
	t.Helper()
	ctx := context.Background()
	if err := s.DecideContractChange(ctx, runID, first, ChangeAccepted, "fine", 2); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideContractChange(ctx, runID, first, ChangeRefused, "again", 0); err == nil {
		t.Error("deciding an accepted request again succeeded, want an error")
	}
	if err := s.DecideContractChange(ctx, runID, second, "maybe", "x", 0); err == nil {
		t.Error("an unknown decision was stored, want an error")
	}
	if err := s.DecideContractChange(ctx, otherRun, second, ChangeRefused, "x", 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("deciding another run's request: err = %v, want ErrNotFound", err)
	}
	got, err := s.ContractChangeByID(ctx, runID, first)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != ChangeAccepted || got.Decision != "fine" || got.ToVersion != 2 || got.DecidedAt.IsZero() ||
		got.Agent != "builder-DEV-2" || got.Change != "add a limit" {
		t.Errorf("ContractChangeByID = %+v, want it accepted to v2 with its decision", got)
	}
	if _, err := s.ContractChangeByID(ctx, runID, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("ContractChangeByID(999): err = %v, want ErrNotFound", err)
	}
}

// acceptRig is run with surface api, v1 frozen, consumers DEV-2 and DEV-3,
// and DEV-2's request against v1.
func acceptRig(t *testing.T) (*Store, Run, ContractChange) {
	t.Helper()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	if err := s.SaveSurface(ctx, Surface{RunID: run.ID, Name: "api"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProposeContract(ctx, run.ID, "api", "builder-DEV-1", "v1 body"); err != nil {
		t.Fatal(err)
	}
	if err := s.FreezeContract(ctx, run.ID, "api", 1); err != nil {
		t.Fatal(err)
	}
	c, err := s.RequestContractChange(ctx, ContractChange{RunID: run.ID, Surface: "api", TicketKey: "DEV-2",
		FromVersion: 1, Change: "add a limit", Reason: "lists are long"})
	if err != nil {
		t.Fatal(err)
	}
	return s, run, c
}

func pausesOf(runID int64, tickets ...string) func(from, cur ContractVersion) []PauseSend {
	return func(from, cur ContractVersion) []PauseSend {
		out := make([]PauseSend, len(tickets))
		for i, k := range tickets {
			out[i] = PauseSend{
				Pause:   Pause{RunID: runID, TicketKey: k, Surface: cur.Surface, FromVersion: from.Version, ToVersion: cur.Version},
				Message: Message{RunID: runID, From: "architect", To: "builder-" + k, Kind: KindBlocking, Body: from.Body + " to " + cur.Body},
				Event:   Event{RunID: runID, Kind: "contract_paused", Subject: k, Body: "{}"},
			}
		}
		return out
	}
}

// acceptedEvent records the decision about the asker, naming the version
// and who was paused.
func acceptedEvent(c ContractChange, paused []string) Event {
	return Event{RunID: c.RunID, Kind: "contract_change_accepted", Subject: c.TicketKey,
		Body: fmt.Sprintf("v%d %s", c.ToVersion, strings.Join(paused, ","))}
}

func TestAcceptContractChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, run, c := acceptRig(t)
	got, paused, err := s.AcceptContractChange(ctx, run.ID, c.ID, "architect", "v2 body", "limits are cheap",
		pausesOf(run.ID, "DEV-2", "DEV-3"), acceptedEvent)
	if err != nil {
		t.Fatal(err)
	}
	// The acceptance and each pause's event are written with the pauses,
	// the acceptance first, so the asker that also consumes ends paused and
	// nothing reacting to a pause records its own events ahead of it.
	assertEvents(t, s, run.ID, "after the accept",
		"contract_change_accepted DEV-2 v2 DEV-2,DEV-3", "contract_paused DEV-2 {}", "contract_paused DEV-3 {}")
	if got.State != ChangeAccepted || got.ToVersion != 2 || got.Decision != "limits are cheap" || got.DecidedAt.IsZero() {
		t.Errorf("AcceptContractChange = %+v, want accepted to v2 with its decision", got)
	}
	if len(paused) != 2 || paused[0] != "DEV-2" || paused[1] != "DEV-3" {
		t.Errorf("paused = %v, want DEV-2 and DEV-3", paused)
	}
	cv, err := s.FrozenContract(ctx, run.ID, "api")
	if err != nil {
		t.Fatal(err)
	}
	if cv.Version != 2 || cv.Author != "architect" || cv.Body != "v2 body" {
		t.Errorf("frozen = %+v, want v2 by the architect", cv)
	}
	ps, err := s.OpenPauses(ctx, run.ID, "DEV-3")
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].Body != "v1 body to v2 body" {
		t.Errorf("DEV-3 pauses = %+v, want one built from v1 and v2", ps)
	}
	if _, _, err := s.AcceptContractChange(ctx, run.ID, c.ID, "architect", "v3", "again", pausesOf(run.ID), acceptedEvent); err == nil {
		t.Error("accepting an accepted request again succeeded, want an error")
	}
	if _, _, err := s.AcceptContractChange(ctx, run.ID, 999, "architect", "v3", "x", pausesOf(run.ID), acceptedEvent); !errors.Is(err, ErrNotFound) {
		t.Errorf("accepting no such request: err = %v, want ErrNotFound", err)
	}
}

// A failure part-way writes nothing: no new version, the old one frozen, no
// pause, and the request still decidable.
func TestAcceptContractChangeFailingWritesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, run, c := acceptRig(t)
	// The second pause is not blocking, which the store refuses after the
	// version, the freeze and the first pause are written.
	_, _, err := s.AcceptContractChange(ctx, run.ID, c.ID, "architect", "v2 body", "x",
		func(from, cur ContractVersion) []PauseSend {
			ps := pausesOf(run.ID, "DEV-2", "DEV-3")(from, cur)
			ps[1].Message.Kind = KindInfo
			return ps
		}, acceptedEvent)
	if err == nil {
		t.Fatal("AcceptContractChange with a bad pause succeeded, want an error")
	}
	assertUnaccepted(t, s, run, c)

	if _, err := s.ProposeContract(ctx, run.ID, "api", "builder-DEV-1", "v2 by the producer"); err != nil {
		t.Fatal(err)
	}
	if err := s.FreezeContract(ctx, run.ID, "api", 2); err != nil {
		t.Fatal(err)
	}
	_, _, err = s.AcceptContractChange(ctx, run.ID, c.ID, "architect", "v3 body", "x", pausesOf(run.ID, "DEV-2"), acceptedEvent)
	if !errors.Is(err, ErrStaleFreeze) {
		t.Fatalf("accepting a request made against v1 with v2 frozen: err = %v, want ErrStaleFreeze", err)
	}
	vs, err := s.ListContractVersions(ctx, run.ID, "api")
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 {
		t.Errorf("%d versions after a stale accept, want 2: it stored one", len(vs))
	}
}

func assertUnaccepted(t *testing.T, s *Store, run Run, c ContractChange) {
	t.Helper()
	ctx := context.Background()
	got, err := s.ContractChangeByID(ctx, run.ID, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != ChangeRequested {
		t.Errorf("request is %s after a failed accept, want requested", got.State)
	}
	vs, err := s.ListContractVersions(ctx, run.ID, "api")
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 1 {
		t.Errorf("%d versions after a failed accept, want only v1", len(vs))
	}
	for _, k := range []string{"DEV-2", "DEV-3"} {
		if ps, err := s.OpenPauses(ctx, run.ID, k); err != nil || len(ps) != 0 {
			t.Errorf("%s pauses = %+v (%v), want none", k, ps, err)
		}
	}
	assertEvents(t, s, run.ID, "after a failed accept")
}
