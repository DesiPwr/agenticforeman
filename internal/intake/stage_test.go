package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// fakeRuntime writes what each stage is set to write into the intake
// directory named in its prompt, and keeps every request.
type fakeRuntime struct {
	dir    string
	writes map[string]map[string]string // stage role to file to text
	reqs   []runtime.Request
}

func (f *fakeRuntime) Start(_ context.Context, req runtime.Request) (runtime.Result, error) {
	f.reqs = append(f.reqs, req)
	for name, text := range f.writes[req.Agent.Role] {
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte(text), 0o600); err != nil {
			return runtime.Result{}, fmt.Errorf("write %s: %w", name, err)
		}
	}
	return runtime.Result{Text: "done"}, nil
}

func newJob(t *testing.T, skills Skills) Job {
	t.Helper()
	return Job{Dir: filepath.Join(t.TempDir(), "intake"), Repo: t.TempDir(), Name: "prd", Version: "1", Epic: "BILL-1",
		Text: "# PRD v1\n", Clauses: testClauses, Skills: skills}
}

func goodWrites() map[string]map[string]string {
	return map[string]map[string]string{
		RoleReview: {QuestionsFile: goodQuestions},
		RoleDraft:  {DraftsFile: goodDrafts, LedgerFile: goodLedger},
	}
}

func TestRunBuiltIn(t *testing.T) {
	j := newJob(t, Skills{})
	rt := &fakeRuntime{dir: j.Dir, writes: goodWrites()}
	out, err := Run(context.Background(), rt, j)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Questions.Questions) != 1 || len(out.Drafts.Tickets) != 2 || len(out.Ledger.Clauses) != 3 {
		t.Errorf("output = %+v", out)
	}
	if len(rt.reqs) != 2 || rt.reqs[0].Agent.Role != RoleReview || rt.reqs[1].Agent.Role != RoleDraft {
		t.Fatalf("requests = %+v", rt.reqs)
	}
	for i, prompt := range []string{reviewPrompt, draftPrompt} {
		checkBuiltIn(t, rt.reqs[i], j, prompt)
	}
	checkInputs(t, j)
}

// checkBuiltIn checks a stage ran on its built-in prompt, in the repo,
// with the contract and without the Skill tool.
func checkBuiltIn(t *testing.T, req runtime.Request, j Job, prompt string) {
	t.Helper()
	if !strings.Contains(req.Brief, prompt) || !strings.Contains(req.Brief, contractText) {
		t.Errorf("%s brief lacks the built-in prompt or the contract", req.Agent.Role)
	}
	if strings.HasPrefix(req.Prompt, "/") || !strings.Contains(req.Prompt, j.Dir) || req.Dir != j.Repo {
		t.Errorf("%s request = prompt %q in %s", req.Agent.Role, req.Prompt, req.Dir)
	}
	if !slices.Contains(req.Args, "--add-dir") || slices.Contains(strings.Split(strings.Join(req.Args, ","), ","), "Skill") {
		t.Errorf("%s args = %q", req.Agent.Role, req.Args)
	}
}

// checkSkill checks a stage invoked skill by name, with the contract and
// the intake directory, and not the built-in prompt.
func checkSkill(t *testing.T, req runtime.Request, j Job, skill, builtIn string) {
	t.Helper()
	if !strings.HasPrefix(req.Prompt, "/"+skill+" ") || strings.Contains(req.Brief, builtIn) {
		t.Errorf("%s: prompt %q, want the skill %s and not the built-in prompt", req.Agent.Role, req.Prompt, skill)
	}
	if !strings.Contains(req.Brief, contractText) || !strings.Contains(req.Prompt, j.Dir) {
		t.Errorf("%s: a skill must still be given the contract and the intake directory", req.Agent.Role)
	}
	if !strings.Contains(strings.Join(req.Args, " "), "Skill") {
		t.Errorf("%s: args %q do not allow the Skill tool", req.Agent.Role, req.Args)
	}
}

// checkInputs checks afm handed the stages the document and its clauses.
func checkInputs(t *testing.T, j Job) {
	t.Helper()
	doc, _ := os.ReadFile(filepath.Join(j.Dir, DocumentFile))
	var cs []IndexedClause
	data, _ := os.ReadFile(filepath.Join(j.Dir, ClausesFile))
	if err := json.Unmarshal(data, &cs); err != nil || string(doc) != j.Text || len(cs) != 3 || cs[0].ID != "prd@v1#1.s1" {
		t.Errorf("inputs = %q, %+v, %v", doc, cs, err)
	}
}

func TestRunSkills(t *testing.T) {
	tests := []struct {
		name           string
		skills         Skills
		review, drafts string // the skill each stage's prompt names, or "" for the built-in
	}{
		{"both", Skills{Review: "team:req-review", Draft: "team:ticket-drafting"}, "team:req-review", "team:ticket-drafting"},
		{"review only", Skills{Review: "team:req-review"}, "team:req-review", ""},
		{"draft only", Skills{Draft: "ticket-drafting"}, "", "ticket-drafting"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := newJob(t, tt.skills)
			rt := &fakeRuntime{dir: j.Dir, writes: goodWrites()}
			if _, err := Run(context.Background(), rt, j); err != nil {
				t.Fatalf("Run: %v", err)
			}
			for i, skill := range []string{tt.review, tt.drafts} {
				builtIn := []string{reviewPrompt, draftPrompt}[i]
				if skill == "" {
					checkBuiltIn(t, rt.reqs[i], j, builtIn)
					continue
				}
				checkSkill(t, rt.reqs[i], j, skill, builtIn)
			}
		})
	}
}

// A drafting skill is asked for the whole ticket it writes, mapped into
// drafts.json, not only the fields afm checks; review is asked as before.
func TestDraftSkillIsAskedForItsWholeTicket(t *testing.T) {
	j := newJob(t, Skills{Review: "team:req-review", Draft: "team:ticket-drafting"})
	rt := &fakeRuntime{dir: j.Dir, writes: goodWrites()}
	if _, err := Run(context.Background(), rt, j); err != nil {
		t.Fatalf("Run: %v", err)
	}
	const whole = "whole ticket"
	if !strings.Contains(rt.reqs[1].Prompt, whole) || !strings.Contains(rt.reqs[1].Prompt, "description") {
		t.Errorf("draft skill prompt %q does not ask for its whole ticket in description", rt.reqs[1].Prompt)
	}
	if strings.Contains(rt.reqs[0].Prompt, whole) {
		t.Errorf("review skill prompt %q asks for a ticket", rt.reqs[0].Prompt)
	}
}

// afm's own drafting prompt writes a description for every draft.
func TestBuiltInDraftPromptAsksForADescription(t *testing.T) {
	for _, want := range []string{"`description`", "As a <who>, I want <what>, so that <why>", "not in", "readers and writers", `"none"`, "reason"} {
		if !strings.Contains(draftPrompt, want) {
			t.Errorf("draft.md does not say %q", want)
		}
	}
}

func TestRunRejects(t *testing.T) {
	tests := []struct {
		name   string
		writes map[string]map[string]string
		want   string
		turns  int
	}{
		{"review writes nothing", map[string]map[string]string{RoleDraft: goodWrites()[RoleDraft]}, "questions.json", 1},
		{"review lacks a field", map[string]map[string]string{RoleReview: {QuestionsFile: `{"answered": []}`}}, `no "questions"`, 1},
		{"draft lacks a field", map[string]map[string]string{
			RoleReview: goodWrites()[RoleReview],
			RoleDraft:  {DraftsFile: strings.Replace(goodDrafts, `"repo": "web", `, "", 1), LedgerFile: goodLedger},
		}, `tickets[1]: no "repo"`, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := newJob(t, Skills{})
			rt := &fakeRuntime{dir: j.Dir, writes: tt.writes}
			_, err := Run(context.Background(), rt, j)
			if !errors.Is(err, ErrMalformed) || !strings.Contains(err.Error(), tt.want) || len(rt.reqs) != tt.turns {
				t.Errorf("err = %v after %d turns, want ErrMalformed naming %q after %d", err, len(rt.reqs), tt.want, tt.turns)
			}
		})
	}
}

// A stage's output left from an earlier intake is not taken as this one's.
func TestRunClearsOldOutput(t *testing.T) {
	j := newJob(t, Skills{})
	if err := os.MkdirAll(j.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(j.Dir, QuestionsFile), []byte(goodQuestions), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRuntime{dir: j.Dir}
	if _, err := Run(context.Background(), rt, j); !errors.Is(err, ErrMalformed) {
		t.Errorf("err = %v, want the old questions.json ignored", err)
	}
}

func TestRunTurnFails(t *testing.T) {
	j := newJob(t, Skills{})
	_, err := Run(context.Background(), failing{}, j)
	if err == nil || !strings.Contains(err.Error(), "review") {
		t.Errorf("err = %v", err)
	}
}

type failing struct{}

func (failing) Start(context.Context, runtime.Request) (runtime.Result, error) {
	return runtime.Result{}, errors.New("no login")
}

// Each stage's agent reports its progress to the job's OnEvent, named by
// its role, so a person can watch an intake as it runs.
func TestStagesReportProgress(t *testing.T) {
	j := newJob(t, Skills{})
	var got []string
	j.OnEvent = func(role string, ev runtime.Event) { got = append(got, role+":"+ev.Text) }
	rt := &fakeRuntime{dir: j.Dir, writes: goodWrites()}
	if _, err := Run(context.Background(), rt, j); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, r := range rt.reqs {
		if r.OnEvent == nil {
			t.Fatalf("%s ran with no OnEvent", r.Agent.Role)
		}
		r.OnEvent(runtime.Event{Kind: runtime.EventText, Text: "reading"})
	}
	if want := []string{RoleReview + ":reading", RoleDraft + ":reading"}; !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
}
