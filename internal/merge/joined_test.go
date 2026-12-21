package merge

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// joinedWorld is world with DEV-1 a ticket that joined the run, writing the
// api contract, while DEV-2's pull request, which uses it, was open. DEV-1 has a pull
// request of its own, open, approved and green.
func joinedWorld() (*fakeHost, fakeTickets, plan.Plan) {
	h, tk, _ := world()
	h.pulls[1] = github.Pull{Number: 1, State: github.Open, HeadSHA: "p1", URL: "u1", BaseRef: "main"}
	h.reviews[1], h.checks["p1"] = approvedBy("ci"), green
	tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "review", PR: 1}
	p := plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"api"}, JoinedAfter: []string{"DEV-2"}},
		{Key: "DEV-2", Consumes: []string{"api"}},
	}, nil)
	return h, tk, p
}

// The open pull request merges without waiting for the ticket that joined
// after it opened; the joiner merges after it.
func TestATicketThatJoinedAfterAPullRequestOpenedMergesAfterIt(t *testing.T) {
	t.Parallel()
	h, tk, p := joinedWorld()
	if got := PlanProducers(p)("DEV-2"); len(got) != 0 {
		t.Errorf("producers of DEV-2 = %+v, want none: DEV-1 joined while its pull request was open", got)
	}
	want := []Producer{{Key: "DEV-2", OpenWhenJoined: "api"}}
	if got := PlanProducers(p)("DEV-1"); !slices.Equal(got, want) {
		t.Errorf("producers of DEV-1 = %+v, want %+v", got, want)
	}
	_, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-1", github.MethodSquash)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "DEV-2 (#2 open on GitHub) had its pull request open when DEV-1 joined the run, and uses the api contract DEV-1 writes") {
		t.Errorf("merging the joiner first: err = %v, want a refusal naming DEV-2", err)
	}
	if _, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash); err != nil {
		t.Fatalf("Merge DEV-2: %v; it was open before DEV-1 joined, so it does not wait on it", err)
	}
	tk["DEV-2"] = store.Ticket{Key: "DEV-2", State: "done", PR: 2}
	if _, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-1", github.MethodSquash); err != nil {
		t.Errorf("Merge DEV-1 after DEV-2: %v", err)
	}
}

// A pull request closed without merging holds the joiner back no longer.
func TestAJoinerDoesNotWaitOnAPullRequestClosedWithoutMerging(t *testing.T) {
	t.Parallel()
	h, tk, p := joinedWorld()
	tk["DEV-2"] = store.Ticket{Key: "DEV-2", State: "closed", PR: 2}
	h.pulls[2] = github.Pull{Number: 2, State: github.Closed, HeadSHA: "c2"}
	if _, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-1", github.MethodSquash); err != nil {
		t.Errorf("Merge DEV-1: %v; DEV-2 closed without merging, so nothing of it is left to merge first", err)
	}
}
