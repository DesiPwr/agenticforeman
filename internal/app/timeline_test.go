package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestBackendTicketTimelineHasEachCIRoundAndBaseMergeInOrder(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for _, e := range []store.Event{
		{Kind: store.EventLeaseGranted, Subject: "api", Body: `{"ticket":"DEV-28","by":"plan"}`},
		{Kind: "agent_session", Subject: "builder-DEV-28", Body: `{"ticket":"DEV-28"}`},
		{Kind: review.EventQAFindings, Subject: "DEV-28", Body: `{"started":"s1","round":0,"findings":[]}`},
		{Kind: review.EventReviewFindings, Subject: "DEV-28", Body: `{"started":"s1","round":0,"findings":[{"severity":"must-fix","summary":"a nil map"}]}`},
		{Kind: scheduler.EventCIFailed, Subject: "DEV-28", Body: `{"head":"h1","checks":["lint"]}`},
		{Kind: scheduler.EventCIRerun, Subject: "DEV-28", Body: `{"head":"h1","checks":["lint"],"why":{"lint":"a timeout"}}`},
		{Kind: scheduler.EventCIFixRound, Subject: "DEV-28", Body: `{"head":"h1","checks":["test"],"round":1,"why":{"test":"a real failure"}}`},
		{Kind: scheduler.EventBaseMerged, Subject: "DEV-28", Body: `{"merge":1,"base":"b1","conflicts":["a.go"],"reviewed":true}`},
		{Kind: scheduler.EventCIPassed, Subject: "DEV-28", Body: `{"head":"h2"}`},
		{Kind: github.EventMerged, Subject: "DEV-28", Body: "merged #8 as c9"},
		// Another ticket's events stay off this ticket's timeline.
		{Kind: scheduler.EventCIFixRound, Subject: "DEV-31", Body: `{"head":"x","checks":["test"],"round":1}`},
		{Kind: "tool_call", Subject: "builder-DEV-28", Body: `{"ticket":"DEV-28"}`},
	} {
		e.RunID = f.run.ID
		if _, err := f.st.AppendEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"planned", "lease", "build", "qa", "review", "pr", "ci_rerun", "ci_fix", "base_merge", "pr", "merged"}
	if kinds := eventKinds(t, steps); !slices.Equal(kinds, want) {
		t.Fatalf("kinds = %v, want %v", kinds, want)
	}
	if !slices.ContainsFunc(steps, func(s api.TimelineStep) bool { return s.Kind == "pr" && s.Title == "Pull request #8 opened" }) {
		t.Errorf("steps = %+v, want the pull request opening", steps)
	}
	if !slices.IsSortedFunc(steps, func(a, b api.TimelineStep) int { return a.At.Compare(b.At) }) {
		t.Errorf("steps = %+v, want oldest first", steps)
	}
	if fix := stepOf(steps, "ci_fix"); fix.Title != "Fix round 1" || fix.Detail != "The builder fixes test on h1: a real failure." {
		t.Errorf("fix round = %+v", fix)
	}
	if base := stepOf(steps, "base_merge"); base.Detail != "Merge 1 brought in b1, with conflicts in a.go; reviewed." {
		t.Errorf("base merge = %+v", base)
	}
	if rv := stepOf(steps, "review"); rv.Title != "Review found 1 to fix" {
		t.Errorf("review = %+v", rv)
	}
}

// A rerun of a check failing only outside the change names its attempt and
// failing tests on the timeline.
func TestBackendTicketTimelineShowsARerunOutsideTheChangeWithItsAttemptAndTests(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	e := store.Event{RunID: f.run.ID, Kind: scheduler.EventCIRerun, Subject: "DEV-28",
		Body: `{"head":"h1","checks":["Integration Shard 3"],"rule":"failing_tests_outside_change","attempt":2,` +
			`"tests":{"Integration Shard 3":["p.TestLock"]},"why":{"Integration Shard 3":"its failing Go tests are outside: p.TestLock (rerun 2 of 2)"}}`}
	if _, err := f.st.AppendEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	rr := stepOf(steps, "ci_rerun")
	if rr.Title != "Rerun 2" || !strings.Contains(rr.Detail, "p.TestLock") || !strings.Contains(rr.Detail, "rerun 2 of 2") {
		t.Errorf("rerun step = %+v, want title Rerun 2 and its failing test and attempt in the detail", rr)
	}
}

// A lease a push took on a surface outside the ticket's plan shows on its
// timeline, saying why it was granted.
func TestBackendTicketTimelineShowsALeaseGrantedForAPush(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	e := store.Event{RunID: f.run.ID, Kind: store.EventLeaseGranted, Subject: "e2e", Body: `{"lease":3,"ticket":"DEV-28","by":"publish"}`}
	if _, err := f.st.AppendEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	l := stepOf(steps, "lease")
	if l.Title != "Lease on e2e" || l.Detail != "Granted before a push that changes files in it, outside the ticket's plan." {
		t.Errorf("lease step = %+v, want the push's grant", l)
	}
}

// A ticket held because CI kept failing for infrastructure reasons says so
// on its timeline, with what failed.
func TestBackendTicketTimelineShowsACIHoldForInfrastructure(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	e := store.Event{RunID: f.run.ID, Kind: scheduler.EventCIHeld, Subject: "DEV-28",
		Body: `{"head":"h1","checks":["PR Conventions"],"why":{"PR Conventions":"gh: Server Error (HTTP 502)"}}`}
	if _, err := f.st.AppendEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	held := stepOf(steps, "held")
	if held.Title != "CI held" || held.Detail != "PR Conventions kept failing for infrastructure reasons after afm's reruns: gh: Server Error (HTTP 502)." {
		t.Errorf("held step = %+v, want the infrastructure failure named", held)
	}
}

// A CI hold for another reason says that reason, not infrastructure.
func TestBackendTicketTimelineShowsWhyCIHeld(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	e := store.Event{RunID: f.run.ID, Kind: scheduler.EventCIHeld, Subject: "DEV-28",
		Body: `{"head":"h1","checks":["e2e"],"reason":"no command runs the check e2e"}`}
	if _, err := f.st.AppendEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	if held := stepOf(steps, "held"); held.Title != "CI held" || held.Detail != "no command runs the check e2e" {
		t.Errorf("held step = %+v, want its reason", held)
	}
}

// A blocker found merged on GitHub, its tracker not done, shows on the
// waiting ticket's timeline.
func TestBackendTicketTimelineSaysABlockerWasFoundMergedOnGitHub(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	body := "Its blocker XY-4018 was found merged on GitHub: pull request #679 in acme/web as abc123, so it waits for it no longer."
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventBlockerMerged, Subject: "DEV-28", Body: body}); err != nil {
		t.Fatal(err)
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(steps, func(s api.TimelineStep) bool { return s.Title == "Blocker merged on GitHub" })
	if i < 0 || steps[i].Detail != body || steps[i].Kind != "planned" {
		t.Errorf("steps = %+v, want a planned step saying the blocker was found merged on GitHub", steps)
	}
}

// A check that waited long on a builder's shell command shows on the
// ticket's timeline, naming the command and the wait; a short
// wait does not.
func TestBackendTicketTimelineShowsALongCheckWaitOnABuilderCommand(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for _, body := range []string{
		`{"check":"make lint","ticket":"DEV-28","commands":[{"id":"builder-DEV-28-toolu_1","command":"go vet ./..."}],"waited_ms":800}`,
		`{"check":"test db setup","ticket":"DEV-28","commands":[{"id":"builder-DEV-28-toolu_2","command":"cd svc && go test ./..."}],"waited_ms":636000}`,
	} {
		e := store.Event{RunID: f.run.ID, Kind: checkoutput.EventWaited, Subject: "DEV-28", Body: body}
		if _, err := f.st.AppendEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	if kinds := eventKinds(t, steps); !slices.Equal(kinds, []string{"planned", "held"}) {
		t.Fatalf("kinds = %v, want the long wait only", kinds)
	}
	held := stepOf(steps, "held")
	if held.Title != "Check waited on a builder command" || held.Detail != "test db setup waited 10m36s for: cd svc && go test ./..." {
		t.Errorf("held step = %+v, want the check, the wait and the command", held)
	}
}

// A ticket waiting for capacity reads as waiting on its timeline, not as
// held for a person.
func TestBackendTicketTimelineSaysACapacityWaitIsAWait(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	e := store.Event{RunID: f.run.ID, Kind: scheduler.EventCapacityWaiting, Subject: "DEV-28", Body: `{"check":"cpu","reason":"CPU idle 0% is under the floor of 25%"}`}
	if _, err := f.st.AppendEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	if w := stepOf(steps, "waiting"); w.Title != "Waiting for capacity" || w.Detail != "CPU idle 0% is under the floor of 25%" {
		t.Errorf("capacity step = %+v, want a wait for capacity with its reason", w)
	}
	if h := stepOf(steps, "held"); h.Title != "" {
		t.Errorf("held step = %+v, want none: nothing waits for a person", h)
	}
}

// A pull request whose head has no check yet says so on its timeline, with
// how long it has waited, and then why afm gave up waiting.
func TestBackendTicketTimelineSaysCIHasReportedNoChecks(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	pending := store.Event{RunID: f.run.ID, Kind: scheduler.EventCIPending, Subject: "DEV-28", Body: `{"pr":8,"head":"h1","no_checks":true}`}
	if _, err := f.st.AppendEvent(ctx, pending); err != nil {
		t.Fatal(err)
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	if w := stepOf(steps, "ci_wait"); w.Title != "Waiting for CI" || w.Detail != "waiting for CI: no checks reported yet (0 min)" {
		t.Errorf("waiting step = %+v, want how long it has waited with no check", w)
	}
	none := store.Event{RunID: f.run.ID, Kind: scheduler.EventCINone, Subject: "DEV-28",
		Body: `{"pr":8,"head":"h1","reason":"no check was reported on h1 in 10 min, so the repo reports no checks"}`}
	if _, err := f.st.AppendEvent(ctx, none); err != nil {
		t.Fatal(err)
	}
	if steps, err = f.b.TicketTimeline(ctx, api.Latest, "DEV-28"); err != nil {
		t.Fatal(err)
	}
	if w := stepOf(steps, "ci_wait"); w.Detail != "waiting for CI: no checks reported yet on h1." {
		t.Errorf("waiting step = %+v, want it no longer counting once afm decided", w)
	}
	if n := stepOf(steps, "held"); n.Title != "No CI" ||
		n.Detail != "no check was reported on h1 in 10 min, so the repo reports no checks. Held: the pack or project does not allow a repo without CI." {
		t.Errorf("no CI step = %+v, want the reason and the hold", n)
	}
}

// eventKinds are the steps' kinds, leaving out the pull request opening,
// whose time is the ticket's save in the fixture rather than an event's.
func eventKinds(t *testing.T, steps []api.TimelineStep) []string {
	t.Helper()
	var kinds []string
	for _, s := range steps {
		if s.At.IsZero() || s.Title == "" || s.Detail == "" {
			t.Errorf("step %+v lacks a time, title or detail", s)
		}
		if s.Kind != "pr" || !strings.HasPrefix(s.Title, "Pull request") {
			kinds = append(kinds, s.Kind)
		}
	}
	return kinds
}

// A ticket continued after a restart says on its timeline whether its base
// was merged before its builder resumed, and why.
func TestBackendTicketTimelineSaysWhyARestartMergedTheBaseOrNot(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		event store.Event
		kind  string
		want  string
	}{
		{"left", store.Event{Kind: scheduler.EventBaseNotMerged, Body: `{"base":"b2","reason":"a dry merge of the base was clean"}`},
			"base_not_merged", "Base b2 not merged: a dry merge of the base was clean."},
		{"merged", store.Event{Kind: scheduler.EventBaseMerged, Body: `{"merge":1,"base":"b2","conflicts":["a.go"],"reason":"a dry merge of the base conflicts in a.go"}`},
			"base_merge", "Merge 1 brought in b2, with conflicts in a.go: a dry merge of the base conflicts in a.go."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newBackendFixture(t)
			ctx := context.Background()
			e := tt.event
			e.RunID, e.Subject = f.run.ID, "DEV-28"
			if _, err := f.st.AppendEvent(ctx, e); err != nil {
				t.Fatal(err)
			}
			steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
			if err != nil {
				t.Fatal(err)
			}
			if s := stepOf(steps, tt.kind); s.Detail != tt.want {
				t.Errorf("step %s = %+v, want detail %q", tt.kind, s, tt.want)
			}
		})
	}
}

func stepOf(steps []api.TimelineStep, kind string) api.TimelineStep {
	if i := slices.IndexFunc(steps, func(s api.TimelineStep) bool { return s.Kind == kind }); i >= 0 {
		return steps[i]
	}
	return api.TimelineStep{}
}

// Each step of applying a person's decision is on the ticket's timeline,
// with who decided, under the contract's existing kinds.
func TestBackendTicketTimelineShowsAppliedDecisions(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	steps := map[string]string{
		scheduler.StepCriteria: "planned", scheduler.StepKept: "planned", scheduler.StepSentBack: "resumed",
		scheduler.StepContract: "contract", scheduler.StepLease: "lease", scheduler.StepResumed: "resumed",
		scheduler.StepOrdered: "planned", scheduler.StepWaitsMerge: "planned", scheduler.StepOtherRepo: "planned",
	}
	order := []string{scheduler.StepCriteria, scheduler.StepKept, scheduler.StepSentBack, scheduler.StepContract, scheduler.StepLease, scheduler.StepResumed,
		scheduler.StepOrdered, scheduler.StepWaitsMerge, scheduler.StepOtherRepo}
	for _, step := range order {
		body := `{"decision_id":7,"ticket":"DEV-28","by":"Naresh","step":"` + step + `","detail":"what changed."}`
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventDecisionApplied, Subject: "DEV-28", Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	var applied []api.TimelineStep
	for _, s := range got {
		if strings.Contains(s.Title, "decision 7") {
			applied = append(applied, s)
		}
	}
	if len(applied) != len(order) {
		t.Fatalf("steps = %+v, want one per applied step", got)
	}
	for i, s := range applied {
		if s.Kind != steps[order[i]] || !strings.Contains(s.Detail, "Decided by Naresh") || !strings.Contains(s.Detail, "what changed.") {
			t.Errorf("step %s = %+v, want kind %s naming who decided", order[i], s, steps[order[i]])
		}
	}
}

// Each step says who did it: one of afm's agents by role and name, afm
// itself, or a person by name where afm knows it.
func TestBackendTicketTimelineSaysWhoDidEachStep(t *testing.T) {
	t.Parallel()
	afm := api.Actor{Kind: api.ActorAFM}
	builder := api.Actor{Kind: api.ActorAgent, Role: "builder", Name: "builder-DEV-28"}
	architect := api.Actor{Kind: api.ActorAgent, Role: "architect"}
	person := func(name string) api.Actor { return api.Actor{Kind: api.ActorPerson, Name: name} }
	tests := []struct {
		name  string
		event store.Event
		want  api.Actor
	}{
		{"a lease from the plan", store.Event{Kind: store.EventLeaseGranted, Subject: "api", Body: `{"ticket":"DEV-28","by":"plan"}`}, afm},
		{"the build starting", store.Event{Kind: "agent_session", Subject: "builder-DEV-28", Body: `{"ticket":"DEV-28"}`}, builder},
		{"the builder's report", store.Event{Kind: "report", Subject: "DEV-28", Body: `{"args":{"status":"done"}}`}, builder},
		{"a contract change asked", store.Event{Kind: "contract_change_requested", Subject: "DEV-28", Body: `{"surface":"api","agent":"builder-DEV-28"}`}, builder},
		{"a contract change the architect accepted", store.Event{Kind: "contract_change_accepted", Subject: "DEV-28", Body: `{"surface":"api","to_version":2}`}, architect},
		{"a contract change the DB agent refused", store.Event{Kind: "contract_change_refused", Subject: "DEV-28", Body: `{"surface":"schema","agent":"db"}`},
			api.Actor{Kind: api.ActorAgent, Role: "db", Name: "db"}},
		{"a pause for a contract change", store.Event{Kind: "contract_paused", Subject: "DEV-28", Body: `{"surface":"api"}`}, afm},
		{"QA", store.Event{Kind: review.EventQAFindings, Subject: "DEV-28", Body: `{"round":0}`}, api.Actor{Kind: api.ActorAgent, Role: "qa"}},
		{"the reviewer", store.Event{Kind: review.EventReviewFindings, Subject: "DEV-28", Body: `{"round":0}`}, api.Actor{Kind: api.ActorAgent, Role: "reviewer"}},
		{"a person approving on GitHub", store.Event{Kind: github.EventApproved, Subject: "DEV-28", Body: "pull request 8 approved by ana, bo"}, person("ana, bo")},
		{"a person asking for changes", store.Event{Kind: github.EventChangesRequested, Subject: "DEV-28", Body: "pull request 8: changes requested by bo"}, person("bo")},
		{"CI failing", store.Event{Kind: scheduler.EventCIFailed, Subject: "DEV-28", Body: `{"checks":["lint"]}`}, afm},
		{"a CI rerun", store.Event{Kind: scheduler.EventCIRerun, Subject: "DEV-28", Body: `{"checks":["lint"]}`}, afm},
		{"a retitle", store.Event{Kind: scheduler.EventCIRetitle, Subject: "DEV-28", Body: `{"checks":["PR Conventions"],"title":"test(orbit): DEV-28 x"}`}, afm},
		{"a CI fix round", store.Event{Kind: scheduler.EventCIFixRound, Subject: "DEV-28", Body: `{"checks":["test"],"round":1}`}, builder},
		{"a base merge", store.Event{Kind: scheduler.EventBaseMerged, Subject: "DEV-28", Body: `{"merge":1,"base":"b1"}`}, afm},
		{"the operator merging", store.Event{Kind: EventOperatorMerged, Subject: "DEV-28", Body: "merged #8 (squash) by naresh as c9"}, person("naresh")},
		{"a merge recorded before afm named who", store.Event{Kind: EventOperatorMerged, Subject: "DEV-28", Body: "merged #8 (squash) as c9"}, person("")},
		{"a merge on GitHub", store.Event{Kind: github.EventMerged, Subject: "DEV-28", Body: "pull request 8 merged as c9"}, person("")},
		{"a merge afm noticed", store.Event{Kind: EventMergeNoticed, Subject: "DEV-28", Body: `{"ticket":"DEV-28","pr":8,"by":"ana"}`}, person("ana")},
		{"a stall", store.Event{Kind: scheduler.EventStalled, Subject: "DEV-28", Body: `{"reason":"tests"}`}, afm},
		{"held for a person", store.Event{Kind: scheduler.EventStallHeld, Subject: "DEV-28", Body: `{"reason":"tests"}`}, afm},
		{"the architect's retry", store.Event{Kind: scheduler.EventStallRetry, Subject: "DEV-28", Body: `{"decision":"retry"}`}, architect},
		{"a person resuming", store.Event{Kind: EventResumeAsked, Subject: "DEV-28", Body: `{"by":"naresh"}`}, person("naresh")},
		{"the run taking the resume", store.Event{Kind: scheduler.EventResumed, Subject: "DEV-28", Body: `{"by":"naresh"}`}, person("naresh")},
		{"a person's decision", store.Event{Kind: scheduler.EventDecisionApplied, Subject: "DEV-28",
			Body: `{"decision_id":7,"by":"Naresh","step":"` + scheduler.StepResumed + `"}`}, person("Naresh")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := eventActors(t, tt.event); len(got) != 1 || got[0] != tt.want {
				t.Fatalf("actors = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// eventActors records one event on DEV-28 and returns the actors of the
// steps it adds. The run starting and the pull request opening are afm's.
func eventActors(t *testing.T, e store.Event) []api.Actor {
	t.Helper()
	f := newBackendFixture(t)
	ctx := context.Background()
	e.RunID = f.run.ID
	if _, err := f.st.AppendEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	var got []api.Actor
	for _, s := range steps {
		if s.Kind == "planned" && strings.HasPrefix(s.Title, "Run ") || strings.HasSuffix(s.Title, " opened") {
			if s.Actor != (api.Actor{Kind: api.ActorAFM}) {
				t.Errorf("%q actor = %+v, want afm", s.Title, s.Actor)
			}
			continue
		}
		got = append(got, s.Actor)
	}
	return got
}

func TestBackendTicketTimelineOfAnUnknownTicketIsNotFound(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	if _, err := f.b.TicketTimeline(context.Background(), api.Latest, "DEV-404"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("unknown ticket: %v, want ErrNotFound", err)
	}
	if _, err := f.b.TicketTimeline(context.Background(), 99, "DEV-28"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("unknown run: %v, want ErrNotFound", err)
	}
}

// A review round run by the pack's gate skill shows the skill's marker on
// the ticket's timeline; one without a marker reads as before.
func TestReviewStepShowsTheGateMarker(t *testing.T) {
	t.Parallel()
	must := []finding{{Severity: "must-fix", Summary: "a nil map"}}
	tests := []struct {
		name   string
		b      eventBody
		detail string
	}{
		{"blocking", eventBody{Round: 0, Findings: must, Marker: "BRANCH-REVIEW: BLOCKING, NEEDS-DOC"},
			"Round 0: a nil map. Back to the builder. The review gate said BRANCH-REVIEW: BLOCKING, NEEDS-DOC."},
		{"ok", eventBody{Round: 1, Marker: "BRANCH-REVIEW: OK"}, "Round 1: nothing must be fixed. The review gate said BRANCH-REVIEW: OK."},
		{"built-in", eventBody{Round: 1}, "Round 1: nothing must be fixed."},
	}
	for _, tt := range tests {
		if got := gateStep("review", "Review", tt.b).Detail; got != tt.detail {
			t.Errorf("%s: detail = %q, want %q", tt.name, got, tt.detail)
		}
	}
}

// A review round whose gate skill could not run what it needed reads as
// incomplete, held for the operator, never as passed.
func TestReviewStepShowsAnIncompleteReview(t *testing.T) {
	t.Parallel()
	b := eventBody{Round: 0, Marker: "BRANCH-REVIEW: OK", Incomplete: "tests were not run"}
	got := gateStep("review", "Review", b)
	want := "Round 0: the review gate could not run: tests were not run. Held for the operator. The review gate said BRANCH-REVIEW: OK."
	if got.Title != "Review incomplete" || got.Detail != want {
		t.Errorf("step = %q / %q, want %q / %q", got.Title, got.Detail, "Review incomplete", want)
	}
}

// A not-run item skipped under a person's earlier allowance names the
// decision and the wording it allowed, apart from what the pack allows.
func TestReviewStepNamesTheAllowanceForARewordedItem(t *testing.T) {
	t.Parallel()
	b := eventBody{Round: 2, Marker: "BRANCH-REVIEW: OK", Skipped: "tickets.py; no S3 listing of the three part objects",
		AllowedSkips: []review.AllowedSkip{{Item: "no S3 listing of the three part objects", Decision: 77,
			Earlier: "the three _part objects were not listed in the store"}}}
	got := gateStep("review", "Review", b)
	want := "Round 2: nothing must be fixed. Not run, as the pack allows: tickets.py. " +
		`Not run, as decision 77 allowed for an earlier round's "the three _part objects were not listed in the store": ` +
		"no S3 listing of the three part objects. The review gate said BRANCH-REVIEW: OK."
	if got.Title != "Review passed" || got.Detail != want {
		t.Errorf("step = %q / %q, want %q / %q", got.Title, got.Detail, "Review passed", want)
	}
}

// What the gate left out under the pack's gate_may_skip is shown on the
// round, passed or held.
func TestReviewStepShowsWhatTheGateSkipped(t *testing.T) {
	t.Parallel()
	b := eventBody{Round: 1, Marker: "BRANCH-REVIEW: OK", Skipped: "tickets.py; the round-memory write"}
	got := gateStep("review", "Review", b)
	want := "Round 1: nothing must be fixed. Not run, as the pack allows: tickets.py; the round-memory write. The review gate said BRANCH-REVIEW: OK."
	if got.Title != "Review passed" || got.Detail != want {
		t.Errorf("step = %q / %q, want %q / %q", got.Title, got.Detail, "Review passed", want)
	}
	b.Incomplete = "go test"
	got = gateStep("review", "Review", b)
	want = "Round 1: the review gate could not run: go test. Held for the operator. Not run, as the pack allows: tickets.py; the round-memory write. " +
		"The review gate said BRANCH-REVIEW: OK."
	if got.Title != "Review incomplete" || got.Detail != want {
		t.Errorf("step = %q / %q, want %q / %q", got.Title, got.Detail, "Review incomplete", want)
	}
}
