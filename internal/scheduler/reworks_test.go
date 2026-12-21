package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// prComments is GitHub with nobody's review on the pull request, keeping
// what afm comments on it.
type prComments struct {
	mu       sync.Mutex
	comments []string
	asked    []string
}

func (p *prComments) ChangeRequest(context.Context, int) (github.ChangeRequest, error) {
	return github.ChangeRequest{}, nil
}

func (p *prComments) CommentOnPR(_ context.Context, _ int, body string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.comments = append(p.comments, body)
	return nil
}

func (p *prComments) RerequestReview(_ context.Context, _ int, who string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, who)
	return nil
}

func (p *prComments) said() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.comments)
}

func reworkRig(t *testing.T, rounds int) (*rig, *prComments, *Scheduler) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	s := r.scheduler(t, 1)
	pc := &prComments{}
	s.d.Reviews, s.d.Reworks, s.cfg.ChangeRounds = pc, r.store, rounds
	return r, pc, s
}

func (r *rig) askRework(t *testing.T, note string) store.Rework {
	t.Helper()
	rw, err := r.store.RequestRework(context.Background(), store.Rework{RunID: r.runID, TicketKey: "DEV-1", By: "naresh", Note: note, PR: 100})
	if err != nil {
		t.Fatal(err)
	}
	return rw
}

func (r *rig) rework(t *testing.T, id int64) store.Rework {
	t.Helper()
	all, err := r.store.ListReworks(context.Background(), "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, rw := range all {
		if rw.ID == id {
			return rw
		}
	}
	t.Fatalf("no rework %d in %+v", id, all)
	return store.Rework{}
}

func TestReworkOnAnOpenPullRequestRunsOneMoreBuilderRoundOnTheSameBranchAndPR(t *testing.T) {
	t.Parallel()
	r, pc, s := reworkRig(t, 2)
	done := runAsync(context.Background(), s)
	waitForTicket(t, r, "DEV-1", StateReview, "")
	rw := r.askRework(t, "Rename the --run flag to --in.")
	waitFor(t, "the round to end", func() bool { return len(pc.said()) == 2 })
	waitForTicket(t, r, "DEV-1", StateReview, "")

	r.checkReworkRound(t)
	said := pc.said()
	holdsAll(t, "first comment", said[0], "naresh", "Rename the --run flag to --in.", "round 1 of 2")
	holdsAll(t, "closing comment", said[1], "What changed", "did it", "checks, QA and review passed")
	if got := r.rework(t, rw.ID); got.TakenAt.IsZero() || !strings.Contains(got.Outcome, "round 1") {
		t.Errorf("rework = %+v, want it taken as round 1", got)
	}
	if got, want := r.changeKinds(t), []string{EventChangesRound}; !slices.Equal(got, want) {
		t.Errorf("change events = %q, want %q", got, want)
	}
	if b := r.roundEvent(t); b.PR != 100 || b.Round != 1 || b.Note != "Rename the --run flag to --in." || !slices.Equal(b.Reviewers, []string{"naresh"}) {
		t.Errorf("round event = %+v, want pull request 100, round 1, the note and who sent it", b)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// checkReworkRound checks DEV-1 had one more builder round: its own session
// resumed with the note, checks, QA and review run again, and the push
// going to the same pull request.
func (r *rig) checkReworkRound(t *testing.T) {
	t.Helper()
	prompts := r.resumes()
	if len(prompts) != 1 {
		t.Fatalf("resumes = %q, want one more builder round", prompts)
	}
	holdsAll(t, "prompt", prompts[0], "naresh", "Rename the --run flag to --in.", "round 1 of 2", "Never push")
	r.builder.mu.Lock()
	session := r.builder.resumes[0].SessionID
	r.builder.mu.Unlock()
	if session != "sess-DEV-1" {
		t.Errorf("resumed session %q, want the builder's own", session)
	}
	r.gate.mu.Lock()
	reviews := r.gate.runs["DEV-1"]
	r.gate.mu.Unlock()
	if reviews != 2 || r.publishes("DEV-1") != 2 {
		t.Errorf("reviewed %d and published %d times, want twice each: checks, QA and review run again", reviews, r.publishes("DEV-1"))
	}
	if n, _ := r.shipper.prOf("DEV-1"); n != 100 || r.ticket(t, "DEV-1").PR != 100 {
		t.Errorf("pull request %d, ticket's %d; want the same pull request 100", n, r.ticket(t, "DEV-1").PR)
	}
}

func (r *rig) roundEvent(t *testing.T) changesBody {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventChangesRound)
	if err != nil || len(evs) == 0 {
		t.Fatalf("round events = %v, %v", evs, err)
	}
	var b changesBody
	if err := json.Unmarshal([]byte(evs[0].Body), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func holdsAll(t *testing.T, what, s string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(s, want) {
			t.Errorf("%s %q does not hold %q", what, s, want)
		}
	}
}

func TestReworkPastTheRoundsHoldsTheTicket(t *testing.T) {
	t.Parallel()
	r, pc, s := reworkRig(t, 1)
	done := runAsync(context.Background(), s)
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.askRework(t, "first ask")
	waitFor(t, "round 1 to end", func() bool { return len(pc.said()) == 2 })
	waitForTicket(t, r, "DEV-1", StateReview, "")
	second := r.askRework(t, "second ask")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.resumes(); len(got) != 1 {
		t.Errorf("resumes = %q, want only the one round", got)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateHeld {
		t.Errorf("state = %q, want held", got)
	}
	if got := r.rework(t, second.ID); !strings.Contains(got.Outcome, "held") {
		t.Errorf("second rework = %+v, want it taken as held", got)
	}
	said := pc.said()
	if len(said) != 3 || !strings.Contains(said[2], "a person") || !strings.Contains(said[2], "second ask") {
		t.Errorf("pull request comments = %q, want the round's two and a note that a person takes it on", said)
	}
	if got, want := r.changeKinds(t), []string{EventChangesRound, EventChangesHeld}; !slices.Equal(got, want) {
		t.Errorf("change events = %q, want %q", got, want)
	}
}

func TestReworkOfAMergedOrClosedPullRequestIsRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, want string
		mark       func(l *loop)
	}{
		{"merged", "merged", func(l *loop) { l.merged["DEV-1"] = true }},
		{"closed", "closed", func(l *loop) { l.closed["DEV-1"] = true }},
		{"not open in this run", "no open pull request", func(*loop) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, pc, s := reworkRig(t, 2)
			rw := r.askRework(t, "too late")
			l := newLoop()
			tc.mark(l)
			s.checkReworks(context.Background(), l)
			got := r.rework(t, rw.ID)
			if got.TakenAt.IsZero() || !strings.Contains(got.Outcome, "refused") || !strings.Contains(got.Outcome, tc.want) {
				t.Errorf("rework = %+v, want it refused as %s", got, tc.want)
			}
			if len(l.inflight) != 0 || len(r.resumes()) != 0 || len(pc.said()) != 0 {
				t.Errorf("inflight %v, resumes %q, comments %q; want nothing sent", l.inflight, r.resumes(), pc.said())
			}
		})
	}
}

func TestReworkWaitsWhileItsTicketIsBuilding(t *testing.T) {
	t.Parallel()
	r, _, s := reworkRig(t, 2)
	rw := r.askRework(t, "after the CI fix")
	l := newLoop()
	l.inflight["DEV-1"] = true
	s.checkReworks(context.Background(), l)
	if got := r.rework(t, rw.ID); !got.TakenAt.IsZero() {
		t.Errorf("rework = %+v, want it left for when its pull request is open again", got)
	}
}
