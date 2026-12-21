package intake

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// The built-in prompts. They do the whole job with nothing but afm and the
// Claude Code CLI; a pack may swap in a team's skill for either stage.
var (
	//go:embed prompts/review.md
	reviewPrompt string
	//go:embed prompts/draft.md
	draftPrompt string
	//go:embed prompts/contract.md
	contractText string
)

// The roles intake's agents run as.
const (
	RoleReview = "intake-review"
	RoleDraft  = "intake-draft"
)

// Runner runs one agent turn. The runtime adapter is one.
type Runner interface {
	Start(ctx context.Context, req runtime.Request) (runtime.Result, error)
}

// Skills are the skills a pack swaps in, by the name the operator's Claude
// Code knows them by; an empty one keeps the built-in prompt.
type Skills struct {
	Review string
	Draft  string
}

// Job is one document to review and draft. Dir is the intake directory afm
// gives the stages; Repo is where they run and look things up. OnEvent,
// when set, hears each stage's agent's progress, by the agent's role.
type Job struct {
	Dir     string
	Repo    string
	Name    string
	Version string
	Epic    string
	Text    string
	Clauses []IndexedClause
	Skills  Skills
	OnEvent func(role string, ev runtime.Event)
}

// Output is what the stages wrote, checked against the contract.
type Output struct {
	Questions Questions
	Drafts    Drafts
	Ledger    Ledger
}

// Run writes the document and its clauses into the intake directory, then
// runs review and draft in turn, each on its built-in prompt or the pack's
// skill, and checks what each wrote before going on.
func Run(ctx context.Context, rt Runner, j Job) (Output, error) {
	q, err := Review(ctx, rt, j)
	if err != nil {
		return Output{}, err
	}
	out := Output{Questions: q}
	if out.Drafts, out.Ledger, err = DraftTickets(ctx, rt, j); err != nil {
		return Output{}, err
	}
	return out, nil
}

// Review writes the document and its clauses into the intake directory,
// runs review on its built-in prompt or the pack's skill, and returns what
// it wrote once that meets the contract. Every earlier output there is
// removed first.
func Review(ctx context.Context, rt Runner, j Job) (Questions, error) {
	if err := prepare(j, QuestionsFile, DraftsFile, LedgerFile); err != nil {
		return Questions{}, err
	}
	if err := stage(ctx, rt, j, RoleReview, j.Skills.Review, reviewPrompt, QuestionsFile); err != nil {
		return Questions{}, err
	}
	q, err := ReadQuestions(j.Dir, j.Clauses)
	if err != nil {
		return Questions{}, fmt.Errorf("review: %w", err)
	}
	return q, nil
}

// DraftTickets writes the clauses again, each with the answers recorded
// against it, and runs draft beside review's questions, which it keeps.
// It returns the drafts and ledger once they meet the contract.
func DraftTickets(ctx context.Context, rt Runner, j Job) (Drafts, Ledger, error) {
	if err := prepare(j, DraftsFile, LedgerFile); err != nil {
		return Drafts{}, Ledger{}, err
	}
	if err := stage(ctx, rt, j, RoleDraft, j.Skills.Draft, draftPrompt, DraftsFile, LedgerFile); err != nil {
		return Drafts{}, Ledger{}, err
	}
	d, l, err := ReadDraft(j.Dir, j.Clauses)
	if err != nil {
		return Drafts{}, Ledger{}, fmt.Errorf("draft: %w", err)
	}
	return d, l, nil
}

// prepare makes the intake directory and writes the stages' inputs. The
// outputs named are removed, so a stage that writes nothing is caught
// rather than its old files read as new.
func prepare(j Job, outputs ...string) error {
	if err := os.MkdirAll(j.Dir, 0o700); err != nil {
		return fmt.Errorf("make the intake directory: %w", err)
	}
	for _, name := range outputs {
		if err := os.Remove(filepath.Join(j.Dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("clear old intake output: %w", err)
		}
	}
	clauses, err := json.MarshalIndent(j.Clauses, "", "  ")
	if err != nil {
		return fmt.Errorf("write clauses: %w", err)
	}
	if err := os.WriteFile(filepath.Join(j.Dir, ClausesFile), clauses, 0o600); err != nil {
		return fmt.Errorf("write clauses: %w", err)
	}
	if err := os.WriteFile(filepath.Join(j.Dir, DocumentFile), []byte(j.Text), 0o600); err != nil {
		return fmt.Errorf("write the document: %w", err)
	}
	return nil
}

// wholeTicket asks a drafting skill for the ticket it would write anyway,
// so nothing of it is lost to the fields afm checks.
const wholeTicket = "Draft each whole ticket as your skill writes it, then map it into drafts.json as the contract says: " +
	"its title, criteria, clauses and dependencies (each with its reason) into their fields, and every other part of it " +
	"into description, in your own order and headings."

// stage runs one stage. A built-in stage gets its prompt as its brief; a
// skill is invoked by name instead. Both are given the contract and the
// directory, so they write the same files.
func stage(ctx context.Context, rt Runner, j Job, role, skill, builtIn string, files ...string) error {
	brief := builtIn + "\n\n" + contractText
	task := fmt.Sprintf("The intake directory is %s. Document %s version %s, for epic %s. Write %s there, as the contract says.",
		j.Dir, j.Name, j.Version, j.Epic, strings.Join(files, " and "))
	prompt := task
	if skill != "" {
		brief, prompt = contractText, "/"+skill+" "+task
	}
	if skill != "" && role == RoleDraft {
		prompt += " " + wholeTicket
	}
	agent := runtime.Agent{Role: role}
	req := runtime.Request{Dir: j.Repo, Brief: brief, Prompt: prompt, Args: stageArgs(j.Dir, skill != ""), Agent: agent, Owner: agent}
	if j.OnEvent != nil {
		req.OnEvent = func(ev runtime.Event) { j.OnEvent(role, ev) }
	}
	_, err := rt.Start(ctx, req)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimPrefix(role, "intake-"), err)
	}
	return nil
}

// stageArgs let a stage read the repo and write only into the intake
// directory; a skill also needs the Skill tool to be invoked.
func stageArgs(dir string, skill bool) []string {
	tools := []string{"Read", "Grep", "Glob", "Bash(git log *)", "Bash(git show *)",
		"Write(/" + dir + "/**)", "Edit(/" + dir + "/**)"}
	if skill {
		tools = append(tools, "Skill")
	}
	return []string{"--permission-mode", "dontAsk", "--add-dir", dir, "--allowedTools", strings.Join(tools, ",")}
}
