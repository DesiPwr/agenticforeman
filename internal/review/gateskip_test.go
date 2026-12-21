package review

import (
	"slices"
	"strings"
	"testing"
)

// skipGate is skillGate with the pack's gate_may_skip and gate_must_run.
func skipGate(t *testing.T, agents *fakeAgents, maySkip, mustRun []string, events *[]Recorded) *Gate {
	t.Helper()
	g := skillGate(t, agents, "rt:branch-review", events)
	g.cfg.GateMaySkip, g.cfg.GateMustRun = maySkip, mustRun
	return g
}

// The not-run list a gate reported, as one not_run.
const xy4549NotRun = "integration tests (make test-integration and the stack_test tool were not available; see above); " +
	"tickets.py was refused; make lint; the /code-review and /security-review engines; the round-memory write (no write tool in this session)"

func notRunReply(notRun string) string {
	return reviewBlock(`{"marker": "BRANCH-REVIEW: OK", "not_run": "` + notRun + `", "findings": []}`)
}

// A review whose only not-run items are ones the pack lets the gate skip,
// with no must-fix, passes, and records what it skipped. Entries match
// whole words, so must-run "make test" is not "make test-integration".
func TestGateMaySkipPassesAReviewMissingOnlySkippableItems(t *testing.T) {
	maySkip := []string{"round-memory write", "TICKETS.PY", "/code-review", "make lint", "integration tests"}
	agents := &fakeAgents{t: t, reviews: []string{notRunReply(xy4549NotRun)}}
	var events []Recorded
	out, err := skipGate(t, agents, maySkip, []string{"go test", "make test"}, &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || out.Incomplete != "" || len(agents.resumes) != 0 {
		t.Fatalf("outcome = %+v, want a pass", out)
	}
	if len(events) != 1 || events[0].Incomplete != "" {
		t.Fatalf("recorded = %+v, want a complete review", events)
	}
	for _, want := range []string{"tickets.py was refused", "round-memory write (no write tool in this session)", "make lint",
		"/security-review engines", "make test-integration and the stack_test tool were not available; see above"} {
		if !strings.Contains(events[0].Skipped, want) {
			t.Errorf("skipped = %q, want it to name %q", events[0].Skipped, want)
		}
	}
}

// A not-run item the pack does not let the gate skip, or one naming a
// command it must run, holds the ticket with only the held items as the
// reason; the skipped ones are still recorded.
func TestGateMustRunHoldsAReviewThatDidNotRunIt(t *testing.T) {
	tests := []struct {
		name, notRun  string
		maySkip       []string
		held, notHeld string
		skipped       string
	}{
		{"must-run item, though also skippable", "go test ./... (no Go toolchain); the round-memory write",
			[]string{"round-memory write", "go test"}, "go test ./...", "round-memory", "the round-memory write"},
		{"item not in may-skip", "tickets.py was refused; the database migration check",
			[]string{"tickets.py"}, "the database migration check", "tickets.py", "tickets.py was refused"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agents := &fakeAgents{t: t, reviews: []string{notRunReply(tt.notRun)}}
			var events []Recorded
			out, err := skipGate(t, agents, tt.maySkip, []string{"go test"}, &events).Run(t.Context(), in(t))
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if out.Passed || !strings.Contains(out.Incomplete, tt.held) || strings.Contains(out.Incomplete, tt.notHeld) {
				t.Fatalf("outcome = %+v, want held for %q only", out, tt.held)
			}
			if len(events) != 1 || events[0].Incomplete != out.Incomplete || events[0].Skipped != tt.skipped {
				t.Fatalf("recorded = %+v, want incomplete %q and skipped %q", events, out.Incomplete, tt.skipped)
			}
		})
	}
}

// A review with a must-fix still goes to a fix round when its not-run items
// are all skippable.
func TestGateMaySkipKeepsMustFixFindings(t *testing.T) {
	blocking := reviewBlock(`{"marker": "BRANCH-REVIEW: BLOCKING", "not_run": "tickets.py", "findings": [{"severity": "must-fix", "file": "a.go", "line": 3, "summary": "nil map write"}]}`)
	agents := &fakeAgents{t: t, reviews: []string{blocking, skillOK}}
	var events []Recorded
	out, err := skipGate(t, agents, []string{"tickets.py"}, nil, &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || len(agents.resumes) != 1 || len(events) != 2 || events[0].Skipped != "tickets.py" {
		t.Fatalf("outcome = %+v, resumes %d, recorded %+v; want a fix round, then a pass", out, len(agents.resumes), events)
	}
}

// A marker flag is a not-run item too, skippable when the pack names it.
func TestGateMaySkipCoversMarkerFlags(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{reviewBlock(`{"marker": "BRANCH-REVIEW: OK, NO-RUNTIME-PLAN", "findings": []}`)}}
	var events []Recorded
	out, err := skipGate(t, agents, []string{"no-runtime-plan"}, nil, &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || len(events) != 1 || !strings.Contains(events[0].Skipped, "NO-RUNTIME-PLAN") {
		t.Fatalf("outcome = %+v, recorded %+v; want a pass that recorded the skipped flag", out, events)
	}
}

// With neither field set, a review that did not run something holds the
// ticket with all of it, as before.
func TestNoSkipFieldsKeepsTodaysHold(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{notRunReply(xy4549NotRun)}}
	var events []Recorded
	out, err := skipGate(t, agents, nil, nil, &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || out.Incomplete != xy4549NotRun {
		t.Fatalf("incomplete = %q, want all of %q", out.Incomplete, xy4549NotRun)
	}
	if len(events) != 1 || events[0].Incomplete != xy4549NotRun || events[0].Skipped != "" {
		t.Fatalf("recorded = %+v, want everything held and nothing skipped", events)
	}
}

// When the run tests inside the stack, the gate reviewer is told to run the
// ticket's integration tests through stack_test rather than report them
// not run; otherwise it is not told of a tool it lacks.
func TestGatePromptPointsIntegrationTestsAtStackTest(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{skillOK, skillOK}}
	var events []Recorded
	g := skillGate(t, agents, "rt:branch-review", &events)
	if _, err := g.Run(t.Context(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	g.cfg.StackTest = true
	if _, err := g.Run(t.Context(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(agents.starts[0].Prompt, "stack_test") {
		t.Errorf("prompt without an in-stack test names stack_test:\n%s", agents.starts[0].Prompt)
	}
	if p := agents.starts[1].Prompt; !strings.Contains(p, "integration tests") || !strings.Contains(p, "stack_test") {
		t.Errorf("prompt with an in-stack test does not point integration tests at stack_test:\n%s", p)
	}
}

// Entries match on their significant words in any order, ignoring case,
// punctuation, backticks, common suffixes and a file extension, so how a
// review words a gap does not matter; a hyphenated word stays one word.
func TestNamesMatchesSignificantWords(t *testing.T) {
	tests := []struct {
		item, entry string
		want        bool
	}{
		{"the round-memory file was not written", "round-memory write", true},
		{"could not run `tickets`", "[tickets.py](<http://tickets.py>)", true},
		{"could not run `tickets`", "tickets.py", true},
		{"Tests were skipped: make test ./...", "make test", true},
		{"make test-integration (no stack)", "make test", false},
		{"make test-integration and the stack_test tool were not available", "make test", false},
		{"integration tests (make test-integration was not available)", "make test", false},
		{"integration tests (make test-integration was not available)", "integration test", true},
		{"(make lint)", "make lint", true},
		{"the /security-review engine", "/security-review engines", true},
		{"the round-memory write", "tickets.py", false},
		{"go vet", "go test", false},
		{"anything", "  ", false},
	}
	for _, tt := range tests {
		if got := names(tt.item, []string{tt.entry}); got != tt.want {
			t.Errorf("names(%q, %q) = %v, want %v", tt.item, tt.entry, got, tt.want)
		}
	}
}

// gate_must_run uses the same matching, and still wins over gate_may_skip.
func TestGateMustRunMatchesSignificantWordsAndWins(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{notRunReply("the Go tests were not run; the round-memory file was not written")}}
	var events []Recorded
	out, err := skipGate(t, agents, []string{"round-memory write", "go test"}, []string{"go test"}, &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || out.Incomplete != "the Go tests were not run" {
		t.Fatalf("outcome = %+v, want held for the Go tests only", out)
	}
	if len(events) != 1 || events[0].Skipped != "the round-memory file was not written" {
		t.Fatalf("recorded = %+v, want the round-memory item skipped", events)
	}
	if strings.Contains(out.Report(), "gate_may_skip") {
		t.Errorf("report suggests a gate_may_skip entry for a must-run item:\n%s", out.Report())
	}
}

// An item that matches nothing holds the ticket naming it as the review
// wrote it, and the hold suggests the gate_may_skip entry that would match.
func TestUnmatchedItemHoldNamesItAndSuggestsAnEntry(t *testing.T) {
	item := "the `database` migration check was skipped (no DB)"
	agents := &fakeAgents{t: t, reviews: []string{notRunReply(item + "; tickets.py was refused")}}
	var events []Recorded
	out, err := skipGate(t, agents, []string{"tickets.py"}, nil, &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || out.Incomplete != item {
		t.Fatalf("incomplete = %q, want exactly %q", out.Incomplete, item)
	}
	report := out.Report()
	if !strings.Contains(report, item) || !strings.Contains(report, "gate_may_skip") {
		t.Fatalf("report does not name the item and suggest an entry:\n%s", report)
	}
	if len(out.Suggested) != 1 || out.Suggested[0].Item != item {
		t.Fatalf("suggested = %+v, want one entry for %q", out.Suggested, item)
	}
	if s := out.Suggested[0].Entry; !strings.Contains(report, s) || !names(item, []string{s}) || strings.Contains(s, "db") {
		t.Errorf("suggested entry %q is not in the report, does not match %q, or keeps the aside", s, item)
	}
}

// A gate worded one unrunnable check differently in each round
// . Round 1's item, and the entry afm suggested for it, which the
// operator allowed by a decision.
const (
	rewordARound1 = "the three _part objects were not listed in the store"
	rewordARound2 = "no S3 listing of the three part objects"
)

func rewordAAllowance() Allowance {
	return Allowance{Decision: 77, Item: rewordARound1, Entry: suggestEntry(rewordARound1)}
}

// The pack's entry for round 1 does not name round 2's wording, which is
// why a ticket once stalled twice.
func TestPackEntryMissesTheRewording(t *testing.T) {
	if !names(rewordARound1, []string{"objects listed store"}) {
		t.Fatalf("the pack entry does not name round 1's item")
	}
	if names(rewordARound2, []string{"objects listed store"}) {
		t.Fatalf("the pack entry names round 2's item; the test no longer shows the stall")
	}
}

// A not-run item the operator allowed for the ticket in an earlier round
// is skipped when a later round words it differently, whether or not the
// pack sets gate_may_skip, and the round records which allowance covered
// it.
func TestAllowanceSkipsARewordedItem(t *testing.T) {
	for _, pack := range []struct {
		name    string
		maySkip []string
	}{{"no pack entries", nil}, {"pack entry for round 1 only", []string{"objects listed store"}}} {
		t.Run(pack.name, func(t *testing.T) {
			agents := &fakeAgents{t: t, reviews: []string{notRunReply(rewordARound2)}}
			var events []Recorded
			g := skipGate(t, agents, pack.maySkip, nil, &events)
			input := in(t)
			input.Allowed = []Allowance{rewordAAllowance()}
			out, err := g.Run(t.Context(), input)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if !out.Passed || out.Incomplete != "" || len(out.Suggested) != 0 {
				t.Fatalf("outcome = %+v, want a pass", out)
			}
			if len(events) != 1 || events[0].Skipped != rewordARound2 {
				t.Fatalf("recorded = %+v, want round 2's item skipped", events)
			}
			want := []AllowedSkip{{Item: rewordARound2, Decision: 77, Earlier: rewordARound1}}
			if !slices.Equal(events[0].Allowed, want) {
				t.Errorf("allowed = %+v, want %+v", events[0].Allowed, want)
			}
		})
	}
}

// An item naming a gate_must_run check is never skipped by an allowance,
// however closely it matches the allowed one.
func TestAllowanceNeverSkipsAMustRunItem(t *testing.T) {
	item := "make test was not run against the store"
	agents := &fakeAgents{t: t, reviews: []string{notRunReply(item)}}
	var events []Recorded
	g := skipGate(t, agents, nil, []string{"make test"}, &events)
	input := in(t)
	input.Allowed = []Allowance{{Decision: 9, Item: "make test could not run against the store", Entry: "make test against store"}}
	out, err := g.Run(t.Context(), input)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || out.Incomplete != item {
		t.Fatalf("outcome = %+v, want it held on %q", out, item)
	}
	if len(events) != 1 || len(events[0].Allowed) != 0 || events[0].Skipped != "" {
		t.Errorf("recorded = %+v, want nothing skipped", events)
	}
}

// An operator let a gate skip the 20-runs-in-a-row criterion by
// one decision and the Unit Tests gate by another. The first
// item and entry are as a real server logged them; the later three
// are the rounds that asked again.
const (
	xy4898Criterion      = "the 20-runs-in-a-row criterion: 3 sequential stack runs here plus 3 in round 1, not 20"
	xy4898CriterionEntry = "20-runs-in-a-row criterion 3 sequential stack runs here plus round 1 20"
	xy4898UnitTests      = "the Unit Tests gate (pytest tests/unit in the CI image)"
	xy4898Round104       = "the 20-runs-in-a-row criterion was not rerun (each of the two stack tests was run once)"
	xy4898Round102       = "the full Unit Tests pytest step (ran ruff and tests/unit/test_ci_integration_selection.py only, the CI image is not available)"
	xy4898Round105       = "the local unit pytest selection (not permitted for the reviewer)"
)

func xy4898Allowances() []Allowance {
	return []Allowance{
		{Decision: 90, Item: xy4898Criterion, Entry: xy4898CriterionEntry},
		{Decision: 97, Item: xy4898UnitTests, Entry: suggestEntry(xy4898UnitTests)},
	}
}

// Each later wording names the same check as an allowance though no
// word of its entry carries over, so the round is skipped against the
// allowance for its subject and no new decision is asked.
func TestAllowanceSkipsRewordingsBySubject(t *testing.T) {
	tests := []struct {
		item     string
		decision int64
		earlier  string
	}{
		{xy4898Round104, 90, xy4898Criterion},
		{xy4898Round102, 97, xy4898UnitTests},
		{xy4898Round105, 97, xy4898UnitTests},
	}
	for _, tt := range tests {
		t.Run(tt.item, func(t *testing.T) {
			agents := &fakeAgents{t: t, reviews: []string{notRunReply(tt.item)}}
			var events []Recorded
			g := skipGate(t, agents, nil, []string{"make test"}, &events)
			input := in(t)
			input.Allowed = xy4898Allowances()
			out, err := g.Run(t.Context(), input)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if !out.Passed || out.Incomplete != "" || len(out.Suggested) != 0 {
				t.Fatalf("outcome = %+v, want a pass with nothing to ask", out)
			}
			want := []AllowedSkip{{Item: tt.item, Decision: tt.decision, Earlier: tt.earlier}}
			if len(events) != 1 || !slices.Equal(events[0].Allowed, want) {
				t.Errorf("recorded = %+v, want allowed %+v", events, want)
			}
		})
	}
}

// A check broader than an allowed one, or sharing words only with an
// allowed item's aside, still holds the ticket and is asked about.
func TestAllowanceBySubjectHoldsABroaderCheck(t *testing.T) {
	for _, item := range []string{"the new stack tests were not run", "the CI tests", "the CI image"} {
		t.Run(item, func(t *testing.T) {
			agents := &fakeAgents{t: t, reviews: []string{notRunReply(item)}}
			var events []Recorded
			g := skipGate(t, agents, nil, []string{"make test"}, &events)
			input := in(t)
			input.Allowed = xy4898Allowances()
			out, err := g.Run(t.Context(), input)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if out.Passed || out.Incomplete != item || len(out.Suggested) != 1 || len(events) != 1 || len(events[0].Allowed) != 0 {
				t.Fatalf("outcome = %+v, recorded %+v; want it held on %q", out, events, item)
			}
		})
	}
}

// A must-run check is still held when its subject is one an allowance
// covers.
func TestAllowanceBySubjectNeverSkipsAMustRunItem(t *testing.T) {
	item := "the local unit pytest selection via make test (not permitted for the reviewer)"
	agents := &fakeAgents{t: t, reviews: []string{notRunReply(item)}}
	var events []Recorded
	g := skipGate(t, agents, nil, []string{"make test"}, &events)
	input := in(t)
	input.Allowed = xy4898Allowances()
	out, err := g.Run(t.Context(), input)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || out.Incomplete != item || len(events) != 1 || len(events[0].Allowed) != 0 {
		t.Fatalf("outcome = %+v, recorded %+v; want it held on %q", out, events, item)
	}
}

// rewords matches a later wording of the same gap, against the earlier
// item or its entry, but not a gap about something else that shares a word
// or two.
func TestRewordsMatchesTheSameGapWorded(t *testing.T) {
	tests := []struct {
		name, item string
		a          Allowance
		want       bool
	}{
		{"round 2", rewordARound2, rewordAAllowance(), true},
		{"same words, other order", "the store listing of three part objects", rewordAAllowance(), true},
		{"entry words all present", "S3 store: the objects were not listed (no credentials)",
			Allowance{Item: "something else entirely", Entry: "objects listed store"}, true},
		{"another part of the same suite", "integration tests for the web UI",
			Allowance{Item: "integration tests for the API", Entry: "integration tests API"}, false},
		{"a longer command", "make test-integration", Allowance{Item: "make test", Entry: "make test"}, false},
		{"one shared word", "the store migration check", rewordAAllowance(), false},
		{"empty allowance", rewordARound2, Allowance{}, false},
		{"a shorter command", "make test", Allowance{Item: "make test-integration", Entry: "make test-integration"}, false},
		{"one subject word", "the unit selection", xy4898Allowances()[1], false},
		{"a broader check than the criterion", "the new stack tests were not run", xy4898Allowances()[0], false},
		{"words of the criterion's account only", "3 sequential stack runs", xy4898Allowances()[0], false},
		{"another check with the same account", "the stack tests: 3 sequential stack runs, not 20", xy4898Allowances()[0], false},
		{"a broader check than Unit Tests", "the CI tests", xy4898Allowances()[1], false},
		{"words of the Unit Tests aside only", "the CI image", xy4898Allowances()[1], false},
		{"a part of the allowed check", "the unit tests for the parser", xy4898Allowances()[1], true},
		{"another criterion", "the 30-runs-in-a-row criterion was not rerun", xy4898Allowances()[0], false},
		{"the same hyphenated phrase spaced", "the 20 runs in a row criterion was not rerun",
			Allowance{Item: "the 20-runs-in-a-row criterion", Entry: "20-runs-in-a-row criterion"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rewords(tt.item, tt.a); got != tt.want {
				t.Errorf("rewords(%q, %+v) = %v, want %v", tt.item, tt.a, got, tt.want)
			}
		})
	}
}

// A gate could not confirm a requirements document's latest version, its
// pinned copy of the requirements repo being older, and worded that
// differently in each of three rounds.
const (
	latestReqsRound1 = "the requirements repo's latest requirements version could not be read, so checked-against was compared only to the pinned 4c7e2a1"
	latestReqsRound2 = "comparison against requirements v0.23: the requirements repo at 9b1e0d4 predates it"
	latestReqsRound3 = "whether requirements v0.22 or v0.23 is the latest (the pinned requirements repo copy is older)"
)

func latestReqsAllowance() Allowance {
	return Allowance{Decision: 41, Item: latestReqsRound1, Entry: suggestEntry(latestReqsRound1)}
}

// Items naming the same document's latest version match an allowance for
// it however differently they are worded; an item on another check does
// not.
func TestRewordsMatchesTheSameVersionedSubject(t *testing.T) {
	tests := []struct {
		name, item string
		want       bool
	}{
		{"round 2", latestReqsRound2, true},
		{"round 3", latestReqsRound3, true},
		{"the requirements repo's latest copy", "the requirements repo's latest copy was not fetched", true},
		{"another check", "the full unit selection", false},
		{"another document's version", "the API spec's latest version could not be read", false},
		{"a version with no subject", "the latest version could not be read", false},
		{"another check on a repo's commit", "integration tests against the repo at abc1234", false},
		{"another repo's latest copy", "the fixtures repo's latest copy was not fetched", false},
	}
	t.Run("an allowance naming only a version", func(t *testing.T) {
		a := Allowance{Item: "the lint under python 3.11", Entry: "lint under python 3.11"}
		if rewords("the tests under python 3.12", a) {
			t.Errorf("a check under another python version matches")
		}
	})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rewords(tt.item, latestReqsAllowance()); got != tt.want {
				t.Errorf("rewords(%q, round 1) = %v, want %v", tt.item, got, tt.want)
			}
		})
	}
}

// A later round that cannot confirm the requirements version, worded
// another way, passes under the earlier skip and records its decision.
func TestAllowanceSkipsTheSameVersionedSubject(t *testing.T) {
	for _, item := range []string{latestReqsRound2, latestReqsRound3} {
		t.Run(item, func(t *testing.T) {
			agents := &fakeAgents{t: t, reviews: []string{notRunReply(item)}}
			var events []Recorded
			g := skipGate(t, agents, nil, []string{"make test"}, &events)
			input := in(t)
			input.Allowed = []Allowance{latestReqsAllowance()}
			out, err := g.Run(t.Context(), input)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if !out.Passed || out.Incomplete != "" || len(out.Suggested) != 0 {
				t.Fatalf("outcome = %+v, want a pass with nothing to ask", out)
			}
			want := []AllowedSkip{{Item: item, Decision: 41, Earlier: latestReqsRound1}}
			if len(events) != 1 || !slices.Equal(events[0].Allowed, want) {
				t.Errorf("recorded = %+v, want allowed %+v", events, want)
			}
		})
	}
}

// An item on another check still holds the ticket under a skip about the
// requirements version.
func TestAllowanceForAVersionHoldsAnotherCheck(t *testing.T) {
	for _, item := range []string{"the full unit selection", "integration tests against the repo at abc1234"} {
		t.Run(item, func(t *testing.T) { holdsUnderLatestReqs(t, item) })
	}
}

func holdsUnderLatestReqs(t *testing.T, item string) {
	t.Helper()
	agents := &fakeAgents{t: t, reviews: []string{notRunReply(item)}}
	var events []Recorded
	g := skipGate(t, agents, nil, []string{"make test"}, &events)
	input := in(t)
	input.Allowed = []Allowance{latestReqsAllowance()}
	out, err := g.Run(t.Context(), input)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || out.Incomplete != item || len(out.Suggested) != 1 || len(events) != 1 || len(events[0].Allowed) != 0 {
		t.Fatalf("outcome = %+v, recorded %+v; want it held on %q", out, events, item)
	}
}
