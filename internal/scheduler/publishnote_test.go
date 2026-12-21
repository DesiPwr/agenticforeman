package scheduler

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// gateSaw is what one gate run was given about publishing.
type gateSaw struct {
	pr        int
	summary   string
	published string
}

// sawPublishing has the rig's gate record what each run was given about
// publishing, and pass with summary as the builder's latest, when set.
func sawPublishing(r *rig, summary string) func() []gateSaw {
	var mu sync.Mutex
	var saw []gateSaw
	r.gate.judge = func(in review.Input, _ int) review.Outcome {
		g := gateSaw{pr: in.PR, summary: in.Summary}
		if in.Published != nil {
			g.published = in.Published(context.Background(), in.Summary)
		}
		mu.Lock()
		saw = append(saw, g)
		mu.Unlock()
		return review.Outcome{Passed: true, Summary: summary}
	}
	return func() []gateSaw {
		mu.Lock()
		defer mu.Unlock()
		return append([]gateSaw(nil), saw...)
	}
}

// A first build's gate, with no pull request yet, is given the
// builder's summary and the description afm will open the pull request
// with, the builder's sections included; and afm publishes the summary the
// gate ended with.
func TestTheGateIsGivenTheTextAfmWillPublish(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-2")
	if err := r.store.SetPRSection(ctx, store.PRSection{RunID: r.runID, TicketKey: "DEV-2", Heading: "Tickets to file", Markdown: "- XY-4100"}); err != nil {
		t.Fatal(err)
	}
	saw := sawPublishing(r, "did it, with the required line")
	if err := finish(t, runAsync(ctx, r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := saw()
	if len(got) != 1 {
		t.Fatalf("gate ran %d times, want 1", len(got))
	}
	if got[0].pr != 0 || got[0].summary != "did it" {
		t.Errorf("gate input PR %d, summary %q; want no pull request and the builder's summary", got[0].pr, got[0].summary)
	}
	for _, want := range []string{"Ticket: [DEV-2]", "## Summary\n\ndid it", "## Acceptance criteria", "## Tickets to file\n\n- XY-4100"} {
		if !strings.Contains(got[0].published, want) {
			t.Errorf("text to publish lacks %q:\n%s", want, got[0].published)
		}
	}
	if w := r.shipper.work("DEV-2").Summary; !strings.HasPrefix(w, "did it, with the required line") {
		t.Errorf("published summary %q, want the gate's latest", w)
	}
}

// A CI fix round's gate runs on a ticket whose pull request is open
// and behind the worktree, and is told which pull request it is.
func TestACIFixRoundsGateIsToldThePullRequestIsOpen(t *testing.T) {
	t.Parallel()
	log := "--- FAIL: TestA\n    a_test.go:12: want 1, got 2"
	r, _, s := ciRig(t, failedOn("h1", 7, log, "internal/a.go", "internal/a_test.go"), passedOn("h2"))
	saw := sawPublishing(r, "")
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := saw()
	if len(got) != 2 {
		t.Fatalf("gate ran %d times, want 2", len(got))
	}
	if got[0].pr != 0 {
		t.Errorf("first gate PR = %d, want none open yet", got[0].pr)
	}
	if got[1].pr == 0 {
		t.Errorf("CI fix round's gate got %+v, want the open pull request", got[1])
	}
}

// A CI fix round gives no summary, and its gate leaves a
// criterion for the CI step. Its push must carry no summary, or ship would
// write afm's sections alone over the builder's summary on the open pull
// request; the first push carries both.
func TestACIFixRoundWithACIStepKeepsTheOpenPullRequestsSummary(t *testing.T) {
	t.Parallel()
	log := "--- FAIL: TestA\n    a_test.go:12: want 1, got 2"
	r, _, s := ciRig(t, failedOn("h1", 7, log, "internal/a.go", "internal/a_test.go"), passedOn("h2"))
	var mu sync.Mutex
	var summaries []string
	r.gate.judge = func(review.Input, int) review.Outcome {
		return review.Outcome{Passed: true, CIStep: []review.CIStep{{Criterion: "CI passes", Check: "test"}}}
	}
	r.shipper.onPublish = func(key string) {
		mu.Lock()
		summaries = append(summaries, r.shipper.works[key].Summary)
		mu.Unlock()
	}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(summaries) != 2 {
		t.Fatalf("published %d times, want 2", len(summaries))
	}
	if !strings.Contains(summaries[0], "did it") || !strings.Contains(summaries[0], "## Checked at the CI step") {
		t.Errorf("first push's summary = %q, want the builder's with the CI step", summaries[0])
	}
	if summaries[1] != "" {
		t.Errorf("CI fix round's push carries summary %q, want none so the open pull request keeps its own", summaries[1])
	}
}

// A gate on a ticket whose pull request is open from an earlier
// round, as one resumed after a hold is, is given that pull request and
// the text afm will publish from the builder's latest summary, which
// Publish writes into the open pull request's description (see ship's
// TestPublishToAnOpenPullRequestWritesTheSummary).
func TestAGateOnAnOpenPullRequestIsGivenTheTextToPublish(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	saw := sawPublishing(r, "")
	j := &job{s: r.scheduler(t, 1), t: readyTicket("DEV-1"), sb: sandbox.Sandbox{Key: "DEV-1", Dir: t.TempDir()},
		session: "sess-DEV-1", pr: 7, summary: "Adds the widget."}
	if err := j.gate(context.Background()); err != nil {
		t.Fatalf("gate: %v", err)
	}
	got := saw()
	if len(got) != 1 || got[0].pr != 7 || got[0].summary != "Adds the widget." {
		t.Fatalf("gate got %+v, want pull request 7 and the builder's summary", got)
	}
	for _, want := range []string{"Ticket: [DEV-1]", "## Summary\n\nAdds the widget.", "## Acceptance criteria"} {
		if !strings.Contains(got[0].published, want) {
			t.Errorf("text to publish lacks %q:\n%s", want, got[0].published)
		}
	}
	if j.summary != "Adds the widget." {
		t.Errorf("job summary = %q after a gate that gave none, want it kept", j.summary)
	}
}
