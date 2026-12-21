package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/conductor"
)

// awaitAsked waits until machine has asked the conductor for work.
func (f *flow) awaitAsked(ctx context.Context, machine string) {
	f.t.Helper()
	asked := func(m string) bool { return strings.HasPrefix(m, "POST /workers/"+machine+"/work") }
	for !slices.ContainsFunc(f.wire.messages(), asked) {
		select {
		case <-ctx.Done():
			f.t.Fatalf("%s never asked for work", machine)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// A review needing a connector the building worker lacks runs on a worker
// that has it: ann builds, bob reviews, the findings are recorded on the
// conductor, and only the builder pushes.
func TestAReviewGoesToTheWorkerWithItsConnector(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	f := newFlow(ctx, t, "ann", "bob")
	f.forRun("linear")
	// bob's owner added linear in their own Claude config; it never crosses.
	f.servers = map[string]string{"bob": `{"linear":{"command":"linear-mcp","env":{"LINEAR_KEY":"bob-own-key-0007"}}}`}
	bob := &quietClaude{file: "bob.txt"}
	f.startWorker(ctx, "ann", &quietClaude{file: "ann.txt"})
	f.startWorker(ctx, "bob", bob, "linear")
	f.awaitAsked(ctx, "bob") // bob's request names its connector before the review is placed
	b := <-f.build(ctx, "ann")
	if b.err != nil {
		t.Fatalf("Build: %v", b.err)
	}
	if f.prs.count() != 1 {
		t.Errorf("%d pull requests opened; want 1", f.prs.count())
	}
	evs, err := f.st.ListEvents(ctx, f.run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var placed, pushedBy, findingsBy []string
	reviewer := ""
	for _, e := range evs {
		wb := readWorker(e.Body)
		switch e.Kind {
		case conductor.EventReviewPlaced:
			placed = append(placed, wb.Machine+": "+wb.Why)
		case conductor.EventPushed:
			pushedBy = append(pushedBy, wb.Machine)
		case conductor.EventGranted:
			if wb.Task == "review" {
				reviewer = wb.Machine
			}
		case "qa_findings", "review_findings":
			findingsBy = append(findingsBy, e.Kind)
		}
	}
	if len(placed) != 1 || reviewer != "bob" {
		t.Errorf("review placed %v, granted to %q; want bob, as ann lacks linear", placed, reviewer)
	}
	if len(pushedBy) == 0 || slices.ContainsFunc(pushedBy, func(m string) bool { return m != "ann" }) {
		t.Errorf("pushed by %v; want only ann, the builder", pushedBy)
	}
	if !slices.Contains(findingsBy, "qa_findings") || !slices.Contains(findingsBy, "review_findings") {
		t.Errorf("findings recorded %v; want QA's and the reviewer's on the conductor", findingsBy)
	}
	wantReviewerOnBob(t, f, bob)
}

// wantReviewerOnBob checks bob's reviewer had the connector the review
// needs, from bob's own config, which never crossed the wire, and that
// afm's hooks, decided by the conductor, held it to reading.
func wantReviewerOnBob(t *testing.T, f *flow, bob *quietClaude) {
	t.Helper()
	bob.mu.Lock()
	defer bob.mu.Unlock()
	if len(bob.reviewerServers) == 0 || !slices.Equal(bob.reviewerServers[0], []string{"afm", "linear"}) {
		t.Errorf("bob's reviewer had MCP servers %v; want afm's hub and linear", bob.reviewerServers)
	}
	if len(bob.reviewerHook) == 0 || !strings.Contains(bob.reviewerHook[0], `"deny"`) || !strings.Contains(bob.reviewerHook[0], "never changes files") {
		t.Errorf("bob's reviewer's write hook answered %v; want it denied", bob.reviewerHook)
	}
	for _, m := range f.wire.messages() {
		if strings.Contains(m, "bob-own-key-0007") || strings.Contains(m, "linear-mcp") {
			t.Errorf("a message on the wire carries bob's server settings: %s", m)
		}
	}
}
