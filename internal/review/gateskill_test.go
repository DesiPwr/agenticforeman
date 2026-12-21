package review

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// skillGate is a gate whose review is a pack's review skill, recording
// each round's review event.
func skillGate(t *testing.T, agents *fakeAgents, skill string, events *[]Recorded) *Gate {
	t.Helper()
	g, err := New(agents, Config{Checks: passing(), MaxRounds: 2, CheckTimeout: 10 * time.Second, GateSkill: skill, GateBase: "main",
		Record: func(_ context.Context, _, kind, body string) {
			if kind != EventReviewFindings {
				return
			}
			var r Recorded
			if err := json.Unmarshal([]byte(body), &r); err != nil {
				t.Fatalf("event body %s: %v", body, err)
			}
			*events = append(*events, r)
		}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return g
}

// The fake plugin skill's replies, as the reviewer reports them.
var (
	skillBlocking = "BRANCH-REVIEW: BLOCKING, NEEDS-DOC\n\n" +
		reviewBlock(`{"marker": "BRANCH-REVIEW: BLOCKING, NEEDS-DOC", "findings": [{"severity": "must-fix", "file": "a.go", "line": 3, "summary": "nil map write"}]}`)
	skillOK          = reviewBlock(`{"marker": "BRANCH-REVIEW: OK", "findings": [{"severity": "should-fix", "file": "b.go", "line": 1, "summary": "rename"}]}`)
	skillNoMarker    = reviewBlock(`{"findings": []}`)
	skillBlockedBare = reviewBlock(`{"marker": "BRANCH-REVIEW: BLOCKING", "findings": []}`)
)

func TestGateSkillBlockingFindingGoesToAFixRound(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{skillBlocking, skillOK}}
	var events []Recorded
	out, err := skillGate(t, agents, "team-review:branch-review --unattended", &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || out.Rounds != 1 {
		t.Fatalf("outcome = %+v, want passed after one fix round", out)
	}
	if len(agents.resumes) != 1 || !strings.Contains(agents.resumes[0].Prompt, "nil map write") {
		t.Fatalf("builder fix rounds = %+v, want one naming the skill's finding", agents.resumes)
	}
	// The skill runs again after the fix round.
	if len(agents.starts) != 2 {
		t.Fatalf("reviewer starts = %d, want the skill run again after the fix", len(agents.starts))
	}
	first := agents.starts[0].Prompt
	for _, want := range []string{"/team-review:branch-review --unattended --base main", "DEV-26", input.Criteria} {
		if !strings.Contains(first, want) {
			t.Errorf("reviewer prompt lacks %q:\n%s", want, first)
		}
	}
	if !strings.Contains(agents.starts[1].Prompt, "nil map write") {
		t.Errorf("second review is not told the last round's findings:\n%s", agents.starts[1].Prompt)
	}
	if len(events) != 2 || events[0].Marker != "BRANCH-REVIEW: BLOCKING, NEEDS-DOC" || events[1].Marker != "BRANCH-REVIEW: OK" {
		t.Fatalf("recorded = %+v, want each round's marker", events)
	}
}

func TestGateSkillOKPasses(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{skillOK}}
	var events []Recorded
	out, err := skillGate(t, agents, "team-review:branch-review", &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || out.Rounds != 0 || len(agents.resumes) != 0 {
		t.Fatalf("outcome = %+v, resumes %d, want a pass with no fix round", out, len(agents.resumes))
	}
	if len(out.Findings) != 1 || out.Findings[0].Severity != ShouldFix {
		t.Fatalf("findings = %+v, want the skill's should-fix kept", out.Findings)
	}
	if out.Incomplete != "" || len(events) != 1 || events[0].Incomplete != "" {
		t.Fatalf("incomplete = %q, recorded %+v; want a complete review", out.Incomplete, events)
	}
}

func TestGateSkillKeepsAGivenBase(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{skillOK}}
	var events []Recorded
	if _, err := skillGate(t, agents, "rt:branch-review --base develop", &events).Run(t.Context(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if p := agents.starts[0].Prompt; !strings.HasPrefix(p, "/rt:branch-review --base develop\n") || strings.Contains(p, "--base main") {
		t.Fatalf("prompt = %q, want the skill line's own --base kept", p)
	}
}

func TestGateSkillUnreadableVerdictIsMustFix(t *testing.T) {
	tests := []struct {
		name, reply, want string
	}{
		{"no marker", skillNoMarker, gateNoVerdict},
		{"blocking with no finding", skillBlockedBare, gateBlockedBare},
		{"marker with no flags", reviewBlock(`{"marker": "BRANCH-REVIEW:", "findings": []}`), gateNoVerdict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agents := &fakeAgents{t: t, reviews: []string{tt.reply, tt.reply, tt.reply}}
			var events []Recorded
			out, err := skillGate(t, agents, "team-review:branch-review", &events).Run(t.Context(), in(t))
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if out.Passed {
				t.Fatal("an unreadable review passed")
			}
			if len(agents.resumes) == 0 || !strings.Contains(agents.resumes[0].Prompt, tt.want) {
				t.Fatalf("resumes = %+v, want a fix round naming %q", agents.resumes, tt.want)
			}
		})
	}
}

func TestGateMarkerFromFirstLine(t *testing.T) {
	// A reviewer that leaves the marker out of the block but starts its
	// reply with it is still read.
	reply := "\nBRANCH-REVIEW: OK, NO-RUNTIME-PLAN\nAll good.\n\n" + reviewBlock(`{"findings": []}`)
	v, err := parseGate(reply)
	if err != nil {
		t.Fatalf("parseGate: %v", err)
	}
	if v.marker != "BRANCH-REVIEW: OK, NO-RUNTIME-PLAN" || len(v.findings) != 0 || v.incomplete == "" {
		t.Fatalf("verdict = %+v, want the first line's marker, read as incomplete", v)
	}
}

// A review that says it could not run what it needed never passes: with no
// must-fix it holds the ticket for the operator, saying what did not run.
func TestGateSkillIncompleteReviewHoldsTheTicket(t *testing.T) {
	tests := []struct {
		name, reply, want string
	}{
		{"marker flag", reviewBlock(`{"marker": "BRANCH-REVIEW: OK, NO-RUNTIME-PLAN", "findings": []}`), "NO-RUNTIME-PLAN"},
		{"needs a document", reviewBlock(`{"marker": "BRANCH-REVIEW: NEEDS-DOC", "findings": []}`), "NEEDS-DOC"},
		{"reported not run", reviewBlock(`{"marker": "BRANCH-REVIEW: OK", "not_run": "unit and integration tests", "findings": []}`),
			"unit and integration tests"},
		// Not "tests": the gate's own test check passed on the head, so an
		// item naming only it would not hold.
		{"report says checks were not run", "Verdict: approve-incomplete. The build checks were not run: no shell.\n\n" +
			reviewBlock(`{"marker": "BRANCH-REVIEW: OK", "findings": []}`), "build checks were not run"},
		{"report says nothing was run", "Read the code only; nothing was run.\n\n" +
			reviewBlock(`{"marker": "BRANCH-REVIEW: OK", "findings": []}`), "nothing was run"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkHeldIncomplete(t, tt.reply, tt.want) })
	}
}

// checkHeldIncomplete runs the gate on one reply and checks it held the
// ticket with no fix round, naming want in the outcome, its report and the
// recorded review event.
func checkHeldIncomplete(t *testing.T, reply, want string) {
	t.Helper()
	agents := &fakeAgents{t: t, reviews: []string{reply}}
	var events []Recorded
	out, err := skillGate(t, agents, "team-review:branch-review --unattended", &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || len(agents.resumes) != 0 {
		t.Fatalf("outcome = %+v, resumes %d; want held with no fix round", out, len(agents.resumes))
	}
	if !strings.Contains(out.Incomplete, want) {
		t.Errorf("incomplete = %q, want it to name %q", out.Incomplete, want)
	}
	if r := out.Report(); !strings.HasPrefix(r, "the review gate could not run: ") || !strings.Contains(r, want) {
		t.Errorf("report = %q, want the reason first", r)
	}
	if len(events) != 1 || !strings.Contains(events[0].Incomplete, want) {
		t.Errorf("recorded = %+v, want the review event marked incomplete", events)
	}
}

// An incomplete review that also found something to fix goes to a fix round
// as any other, and is recorded incomplete.
func TestGateSkillIncompleteWithMustFixGoesToAFixRound(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{skillBlocking, skillOK}}
	var events []Recorded
	out, err := skillGate(t, agents, "team-review:branch-review", &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || len(agents.resumes) != 1 || out.Incomplete != "" {
		t.Fatalf("outcome = %+v, resumes %d; want a pass after one fix round", out, len(agents.resumes))
	}
	if len(events) != 2 || !strings.Contains(events[0].Incomplete, "NEEDS-DOC") || events[1].Incomplete != "" {
		t.Fatalf("recorded = %+v, want only the first round incomplete", events)
	}
}

// The gate skill runs its commands with the ticket's sandbox environment
// and is told where the ticket's stack listens, as QA is.
func TestGateSkillRunsInTheTicketsSandbox(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{skillOK}}
	var events []Recorded
	i := in(t)
	i.Env = []string{"COMPOSE_PROJECT_NAME=afm1-dev-26"}
	i.Stack = "Your stack runs as the Docker Compose project afm1-dev-26, with its own database."
	if _, err := skillGate(t, agents, "rt:branch-review", &events).Run(t.Context(), i); err != nil {
		t.Fatalf("Run: %v", err)
	}
	req := agents.starts[0]
	if !slices.Equal(req.Env, i.Env) {
		t.Errorf("reviewer env = %v, want the ticket's %v", req.Env, i.Env)
	}
	if !strings.Contains(req.Prompt, i.Stack) {
		t.Errorf("reviewer prompt lacks the ticket's stack:\n%s", req.Prompt)
	}
}

// The review after a CI fix round is a second run of the gate on a
// recreated worktree; its reviewer starts with the first round's allowed
// tools, the pack's gate tools among them, and the same brief.
func TestGateSkillReviewAfterACIFixRoundHasTheFirstRoundsTools(t *testing.T) {
	args := []string{"--permission-mode", "dontAsk", "--allowedTools", "Read,Grep,Glob,Bash(git diff *),Bash(git log *),Bash(git show *),Skill,Bash(go test *)",
		"--disallowedTools", "Write,Edit,MultiEdit,NotebookEdit"}
	agents := &fakeAgents{t: t, reviews: []string{skillOK, skillOK}}
	g, err := New(agents, Config{Checks: passing(), MaxRounds: 2, CheckTimeout: 10 * time.Second, GateSkill: "rt:branch-review", GateBase: "main",
		ReviewerArgs: slices.Clone(args)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := g.Run(t.Context(), in(t)); err != nil {
		t.Fatalf("first review: %v", err)
	}
	// The CI fix round recreates the worktree and resumes the builder.
	after := in(t)
	after.Env = []string{"COMPOSE_PROJECT_NAME=afm1-dev-26"}
	if _, err := g.Run(t.Context(), after); err != nil {
		t.Fatalf("review after the CI fix round: %v", err)
	}
	if len(agents.starts) != 2 {
		t.Fatalf("reviewer starts = %d, want one per review", len(agents.starts))
	}
	first, second := agents.starts[0], agents.starts[1]
	// Each worktree's own notes folder aside, the tools are the same.
	a, b := withoutNotes(t, first), withoutNotes(t, second)
	if !slices.Equal(a, b) || !strings.Contains(strings.Join(a, " "), args[3]) {
		t.Errorf("reviewer args after the CI fix round = %v, first round %v, want both with %v", second.Args, first.Args, args[3])
	}
	if second.Brief != first.Brief || second.Agent != first.Agent {
		t.Errorf("reviewer after the CI fix round = brief %q agent %+v, want the first round's %q %+v", second.Brief, second.Agent, first.Brief, first.Agent)
	}
}

// withoutNotes is a reviewer's args with its ticket's notes folder written
// as NOTES, so two tickets' args compare.
func withoutNotes(t *testing.T, req runtime.Request) []string {
	t.Helper()
	i := slices.Index(req.Args, "--add-dir")
	if i < 0 || i+1 >= len(req.Args) {
		t.Fatalf("reviewer args %v give no notes folder", req.Args)
	}
	notes := req.Args[i+1]
	out := make([]string, len(req.Args))
	for j, a := range req.Args {
		out[j] = strings.ReplaceAll(a, notes, "NOTES")
	}
	return out
}

// With no gate skill the reviewer is afm's built-in one, prompt and brief
// unchanged, and its round records no marker.
func TestNoGateSkillKeepsTheBuiltInReviewer(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	var events []Recorded
	i := in(t)
	if _, err := skillGate(t, agents, "", &events).Run(t.Context(), i); err != nil {
		t.Fatalf("Run: %v", err)
	}
	req := agents.starts[0]
	if req.Brief != reviewerBrief || req.Prompt != reviewPrompt(i, passing(), nil, nil)+publishNote(t.Context(), i) {
		t.Fatalf("reviewer request changed with no gate skill:\nbrief %q\nprompt %q", req.Brief, req.Prompt)
	}
	if len(events) != 1 || events[0].Marker != "" {
		t.Fatalf("recorded = %+v, want no marker", events)
	}
}
