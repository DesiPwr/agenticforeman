package review

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// placeholderSkill is the gate skill these tests run; afm knows nothing of it.
const placeholderSkill = "team:review"

// runGate is a gate running the placeholder skill with cfg's gate run
// settings, two fix rounds and passing checks.
func runGate(t *testing.T, agents *fakeAgents, cfg Config) *Gate {
	t.Helper()
	cfg.Checks = cmpChecks(cfg.Checks)
	cfg.MaxRounds, cfg.CheckTimeout = 2, 10*time.Second
	cfg.GateSkill, cfg.GateBase = placeholderSkill, "main"
	g, err := New(agents, cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return g
}

func cmpChecks(c []Check) []Check {
	if len(c) == 0 {
		return passing()
	}
	return c
}

// commitIn adds a commit to dir, as a builder's fix round does.
func commitIn(t *testing.T, dir, file string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", file)
	gitIn(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "fix")
}

// skillLine is the first line of a reviewer prompt: the skill as invoked.
func skillLine(req runtime.Request) string {
	line, _, _ := strings.Cut(req.Prompt, "\n")
	return line
}

// argAfter is the word after flag in line, or "" when flag is not there.
func argAfter(line, flag string) string {
	fs := strings.Fields(line)
	if i := slices.Index(fs, flag); i >= 0 && i+1 < len(fs) {
		return fs[i+1]
	}
	return ""
}

func TestGateRanArgListsChecksPassedOnTheCommitReviewed(t *testing.T) {
	i := in(t)
	agents := &fakeAgents{t: t, reviews: []string{skillBlocking, skillOK}, onResume: func() { commitIn(t, i.Dir, "fix.go") }}
	var files []gatenotes.RanFile
	agents.onReview = func(_ context.Context, req runtime.Request) error {
		path := argAfter(skillLine(req), "--ran-checks")
		b, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("ran-checks file %q: %v", path, err)
			return nil
		}
		var f gatenotes.RanFile
		if err := json.Unmarshal(b, &f); err != nil {
			t.Errorf("ran-checks %s: %v", b, err)
		}
		files = append(files, f)
		return nil
	}
	out, err := runGate(t, agents, Config{GateRanArg: "--ran-checks"}).Run(t.Context(), i)
	if err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v", out, err)
	}
	head := strings.TrimSpace(gitIn(t, i.Dir, "rev-parse", "HEAD"))
	if len(files) != 2 || files[1].Commit != head || files[0].Commit == head {
		t.Fatalf("ran-checks commits = %+v, want the first round's then the fix's %s", files, head)
	}
	want := []gatenotes.Check{{Name: "lint", Command: "true"}, {Name: "test", Command: "echo tests ok"}}
	for _, f := range files {
		if f.Result != "passed" || !slices.Equal(f.Checks, want) {
			t.Errorf("ran-checks = %+v, want both passed checks", f)
		}
	}
	// afm's QA, which is not the gate skill, is given no such file.
	if strings.Contains(agents.qaStarts[0].Prompt, "--ran-checks") {
		t.Errorf("QA was given the ran-checks flag")
	}
}

func TestGateWithoutRanArgIsGivenNoFile(t *testing.T) {
	i := in(t)
	agents := &fakeAgents{t: t, reviews: []string{skillOK}}
	if _, err := runGate(t, agents, Config{}).Run(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	if line := skillLine(agents.starts[0]); line != "/"+placeholderSkill+" --base main" {
		t.Fatalf("skill line = %q, want the skill and its base only", line)
	}
	root, err := gatenotes.Root(t.Context(), i.Dir, i.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "ran-checks.json")); !os.IsNotExist(err) {
		t.Fatalf("ran-checks file written without gate_ran_arg: %v", err)
	}
}

func TestGateNotesSurviveAFixRoundAndARestart(t *testing.T) {
	i := in(t)
	var seen []string
	agents := &fakeAgents{t: t, reviews: []string{skillBlocking, skillOK, skillOK}}
	agents.onReview = func(_ context.Context, req runtime.Request) error {
		dir := argAfter(skillLine(req), "--notes")
		if !strings.Contains(req.Prompt, dir) || dir == "" {
			t.Errorf("prompt does not name the notes folder %q", dir)
		}
		if !slices.Contains(req.Args, dir) || !slices.ContainsFunc(req.Args, func(a string) bool { return strings.Contains(a, "Edit(/"+dir+"/**)") }) {
			t.Errorf("reviewer args %v do not let it write only %s", req.Args, dir)
		}
		b, _ := os.ReadFile(filepath.Join(dir, "rounds.md"))
		seen = append(seen, string(b))
		return os.WriteFile(filepath.Join(dir, "rounds.md"), append(b, 'x'), 0o600)
	}
	cfg := Config{GateNotesArg: "--notes", ReviewerArgs: []string{"--permission-mode", "dontAsk", "--allowedTools", "Read,Skill",
		"--disallowedTools", "Write,Edit,MultiEdit,NotebookEdit"}}
	defer func() {
		args := agents.starts[0].Args
		if got := args[slices.Index(args, "--disallowedTools")+1]; got != "MultiEdit,NotebookEdit" {
			t.Errorf("disallowed = %q, want Write and Edit let through for the notes folder alone", got)
		}
	}()
	if _, err := runGate(t, agents, cfg).Run(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	// A restart: a new gate on the same ticket.
	if _, err := runGate(t, agents, cfg).Run(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(seen, []string{"", "x", "xx"}) {
		t.Fatalf("notes each round saw = %q, want them kept through a fix round and a restart", seen)
	}
	if st := gitIn(t, i.Dir, "status", "--porcelain"); st != "" {
		t.Fatalf("notes reached the worktree: %q", st)
	}
}

func TestGateWithoutNotesArgStillGetsItsFolderButNoFlag(t *testing.T) {
	i := in(t)
	agents := &fakeAgents{t: t, reviews: []string{skillOK}}
	if _, err := runGate(t, agents, Config{}).Run(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	dir, err := gatenotes.Notes(t.Context(), i.Dir, i.Key)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(skillLine(agents.starts[0]), dir) || !strings.Contains(agents.starts[0].Prompt, dir) {
		t.Fatalf("prompt = %q, want the notes folder named but not as a flag", agents.starts[0].Prompt)
	}
}

// waitBoth makes QA and the reviewer each wait, up to a second, for the
// other to have started, so they pass only when they run together.
func waitBoth(agents *fakeAgents) (together func() bool) {
	qaIn, revIn := make(chan struct{}), make(chan struct{})
	var missed atomic.Bool
	var qaOnce, revOnce bool
	wait := func(other chan struct{}) {
		select {
		case <-other:
		case <-time.After(time.Second):
			missed.Store(true)
		}
	}
	agents.onQA = func(runtime.Request) {
		if !qaOnce {
			qaOnce = true
			close(qaIn)
			wait(revIn)
		}
	}
	agents.onReview = func(context.Context, runtime.Request) error {
		if !revOnce {
			revOnce = true
			close(revIn)
			wait(qaIn)
		}
		return nil
	}
	return func() bool { return !missed.Load() }
}

func TestGateWithQARunsAlongsideQA(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{skillOK}}
	together := waitBoth(agents)
	out, err := runGate(t, agents, Config{GateWithQA: true}).Run(t.Context(), in(t))
	if err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v", out, err)
	}
	if !together() || len(agents.qaStarts) != 1 || len(agents.starts) != 1 {
		t.Fatalf("together = %v, QA %d, reviews %d: want one of each, run together", together(), len(agents.qaStarts), len(agents.starts))
	}
}

func TestGateWithoutWithQARunsAfterQA(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{skillOK}}
	var qaDone bool
	agents.onQA = func(runtime.Request) { qaDone = true }
	agents.onReview = func(context.Context, runtime.Request) error {
		if !qaDone {
			t.Error("the gate started before QA ended")
		}
		return nil
	}
	if out, err := runGate(t, agents, Config{}).Run(t.Context(), in(t)); err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v", out, err)
	}
}

func TestGateWithQAEitherMustFixStartsAFixRound(t *testing.T) {
	for name, tt := range map[string]struct {
		qas, reviews []string
		want         []string
	}{
		"QA":   {qas: []string{qaMissed, qaClean}, reviews: []string{skillOK, skillOK}, want: []string{"empty list returns 500"}},
		"gate": {qas: []string{qaClean, qaClean}, reviews: []string{skillBlocking, skillOK}, want: []string{"nil map write"}},
		"both": {qas: []string{qaMissed, qaClean}, reviews: []string{skillBlocking, skillOK}, want: []string{"empty list returns 500", "nil map write"}},
	} {
		t.Run(name, func(t *testing.T) {
			agents := &fakeAgents{t: t, qas: tt.qas, reviews: tt.reviews}
			out, err := runGate(t, agents, Config{GateWithQA: true}).Run(t.Context(), in(t))
			if err != nil || !out.Passed || out.Rounds != 1 || len(agents.resumes) != 1 {
				t.Fatalf("Run = %+v, %v, fix rounds %d; want passed after one fix round", out, err, len(agents.resumes))
			}
			assertOneFixRoundFor(t, agents, tt.want)
		})
	}
}

// assertOneFixRoundFor checks the fix round named each of want, and that QA
// and the gate both ran again after it.
func assertOneFixRoundFor(t *testing.T, agents *fakeAgents, want []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(agents.resumes[0].Prompt, w) {
			t.Errorf("fix prompt lacks %q:\n%s", w, agents.resumes[0].Prompt)
		}
	}
	if len(agents.qaStarts) != 2 || len(agents.starts) != 2 {
		t.Fatalf("QA %d, reviews %d: want both run again after the fix", len(agents.qaStarts), len(agents.starts))
	}
}

func TestGateTimeCapHoldsTheTicketWithOneItem(t *testing.T) {
	agents := &fakeAgents{t: t}
	agents.onReview = func(ctx context.Context, _ runtime.Request) error {
		<-ctx.Done()
		return ctx.Err()
	}
	out, err := runGate(t, agents, Config{GateTimeCap: 50 * time.Millisecond}).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || len(agents.resumes) != 0 {
		t.Fatalf("outcome = %+v, want held without a fix round", out)
	}
	for _, want := range []string{"ran past its time cap of 50ms", "/" + placeholderSkill, "round 0"} {
		if !strings.Contains(out.Incomplete, want) {
			t.Errorf("held for %q, want it to say %q", out.Incomplete, want)
		}
	}
	if strings.Count(out.Report(), "time cap") != 1 {
		t.Errorf("report = %q, want one item about the cap", out.Report())
	}
}

func TestGateWithoutTimeCapWaitsForTheSkill(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{skillOK}}
	agents.onReview = func(ctx context.Context, _ runtime.Request) error {
		select {
		case <-time.After(100 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if out, err := runGate(t, agents, Config{}).Run(t.Context(), in(t)); err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v", out, err)
	}
}

func TestGateTimeCapDoesNotHideAnotherError(t *testing.T) {
	agents := &fakeAgents{t: t}
	boom := errors.New("crashed")
	agents.onReview = func(context.Context, runtime.Request) error { return boom }
	_, err := runGate(t, agents, Config{GateTimeCap: time.Hour}).Run(t.Context(), in(t))
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the reviewer's own", err)
	}
}

func TestGateSkipsQAOnlyWhenSet(t *testing.T) {
	for _, skip := range []bool{false, true} {
		agents := &fakeAgents{t: t, reviews: []string{skillOK}}
		out, err := runGate(t, agents, Config{GateSkipsQA: skip}).Run(t.Context(), in(t))
		if err != nil || !out.Passed {
			t.Fatalf("skip %v: Run = %+v, %v", skip, out, err)
		}
		if want := map[bool]int{false: 1, true: 0}[skip]; len(agents.qaStarts) != want {
			t.Errorf("skip %v: QA ran %d times, want %d", skip, len(agents.qaStarts), want)
		}
	}
}

func TestSkipsQAWithoutAGateSkillKeepsQA(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	g, err := New(agents, Config{Checks: passing(), MaxRounds: 1, CheckTimeout: 10 * time.Second, GateSkipsQA: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Run(t.Context(), in(t)); err != nil {
		t.Fatal(err)
	}
	if len(agents.qaStarts) != 1 {
		t.Fatalf("QA ran %d times, want afm's own QA kept without a gate skill", len(agents.qaStarts))
	}
}

// The gate skill reads the run's reference repos as QA does: a read-only
// folder for each, named in its prompt with repo and ref, and no write
// rule beyond its notes folder.
func TestGateReadsTheRunsReferenceRepos(t *testing.T) {
	i := in(t)
	i.ReadDirs = []string{"/refs/acme/product/ff0a78ee", "/refs/acme/proto/0b1c2d3e"}
	i.References = "Reference repos: acme/product at origin/main: /refs/acme/product/ff0a78ee; acme/proto at v2: /refs/acme/proto/0b1c2d3e"
	agents := &fakeAgents{t: t, reviews: []string{skillOK}}
	cfg := Config{ReviewerArgs: []string{"--permission-mode", "dontAsk", "--allowedTools", "Read,Skill"}}
	if _, err := runGate(t, agents, cfg).Run(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	req := agents.starts[0]
	for _, d := range i.ReadDirs {
		if j := slices.Index(req.Args, d); j < 1 || req.Args[j-1] != "--add-dir" {
			t.Errorf("gate args = %q, want --add-dir %s", req.Args, d)
		}
		if strings.Contains(strings.Join(req.Args, " "), "Edit(/"+d) {
			t.Errorf("gate args = %q, let it write in reference %s", req.Args, d)
		}
	}
	for _, want := range []string{"acme/product at origin/main: /refs/acme/product/ff0a78ee", "acme/proto at v2: /refs/acme/proto/0b1c2d3e"} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("gate prompt does not name reference %q:\n%s", want, req.Prompt)
		}
	}
}

// A run with no references starts the gate exactly as before: only the
// notes folder is added.
func TestGateWithoutReferencesAddsOnlyItsNotes(t *testing.T) {
	i := in(t)
	agents := &fakeAgents{t: t, reviews: []string{skillOK}}
	if _, err := runGate(t, agents, Config{ReviewerArgs: []string{"--permission-mode", "dontAsk"}}).Run(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	notes, err := gatenotes.Notes(t.Context(), i.Dir, i.Key)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--permission-mode", "dontAsk", "--add-dir", notes, "--allowedTools", "Edit(/" + notes + "/**)"}
	if got := agents.starts[0].Args; !slices.Equal(got, want) {
		t.Errorf("gate args = %q, want %q", got, want)
	}
	if strings.Contains(agents.starts[0].Prompt, "Reference repos") {
		t.Errorf("gate prompt names references it was not given:\n%s", agents.starts[0].Prompt)
	}
}
