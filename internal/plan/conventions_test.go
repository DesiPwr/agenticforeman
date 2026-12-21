package plan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// git runs git in dir, failing the test on an error.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// gitRepo makes dir a git repo, if it is not one, and tracks every file in
// it, as the operator's clone tracks its CLAUDE.md files.
func gitRepo(t *testing.T, dir string) {
	t.Helper()
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A")
}

func writeText(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const repoClaude = `# CLAUDE.md

## Git & PR Conventions

- Branches: ` + "`{type}/{KEY}-{slug}`" + `, e.g. fix/XY-12-keep-it.
- PR titles: ` + "`{type}({scope}): {KEY} {summary}`" + `
`

const globalClaude = "@~/team/CLAUDE.md\n\nBe short.\n"

const teamClaude = "Commit subjects are `{type}({scope}): {summary} ({KEY})`.\n"

// allShapesReply is the architect's reply naming every shape it found.
const allShapesReply = `{"branch": {"template": "{type}/{KEY}-{slug}", "file": "CLAUDE.md", "quote": "Branches: ` + "`{type}/{KEY}-{slug}`" + `"},
 "pr_title": {"template": "{type}({scope}): {KEY} {summary}", "file": "CLAUDE.md", "quote": "PR titles: ` + "`{type}({scope}): {KEY} {summary}`" + `"},
 "commit": {"template": "{type}({scope}): {summary} ({KEY})", "file": "HOME/team/CLAUDE.md", "quote": "Commit subjects are"},
 "reason": "the repo's Git section and the team rules"}`

const noConventions = `{"branch": {"template": ""}, "pr_title": {"template": ""}, "commit": {"template": ""}, "reason": "the files state no shapes"}`

// conventionsRepo is a repo and a home whose CLAUDE.md files state each
// shape: the repo's the branch and title, the global one's import the commit.
func conventionsRepo(t *testing.T) (repo, home string) {
	t.Helper()
	repo, home = t.TempDir(), t.TempDir()
	writeText(t, filepath.Join(repo, "CLAUDE.md"), repoClaude)
	writeText(t, filepath.Join(home, ".claude", "CLAUDE.md"), globalClaude)
	writeText(t, filepath.Join(home, "team", "CLAUDE.md"), teamClaude)
	gitRepo(t, repo)
	return repo, home
}

func namingPlanner(t *testing.T, st *store.Store, runID int64, rt Runner, repo, home string, pack naming.Shapes) *Planner {
	t.Helper()
	gitRepo(t, repo)
	p, err := NewPlanner(newArchitect(t, st, runID, rt), st, PlannerConfig{RunID: runID, Repo: repo, Home: home, Pack: pack})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func oneTicket() []Ticket {
	return []Ticket{{Key: "XY-12", Title: "fix(unlock): Unlock keeps badge"}}
}

func TestReadConventionFilesFollowsImports(t *testing.T) {
	t.Parallel()
	repo, home := conventionsRepo(t)
	writeText(t, filepath.Join(repo, "web", "CLAUDE.md"), "web rules\n")
	writeText(t, filepath.Join(repo, "node_modules", "x", "CLAUDE.md"), "not ours\n")
	gitRepo(t, repo)
	files, err := ReadConventionFiles(t.Context(), repo, home)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"CLAUDE.md", "web/CLAUDE.md", "HOME/.claude/CLAUDE.md", "HOME/team/CLAUDE.md"}
	if paths := conventionPaths(files, home); !slices.Equal(paths, want) {
		t.Errorf("files = %v, want %v", paths, want)
	}
}

func conventionPaths(files []ConventionFile, home string) []string {
	var paths []string
	for _, f := range files {
		paths = append(paths, strings.ReplaceAll(f.Path, home, "HOME"))
	}
	return paths
}

// Claude Code keeps agent worktrees under .claude/worktrees, each a whole
// checkout with its own CLAUDE.md files. Only the files the repo's git
// tracks are read, and an import into a nested checkout is not followed.
func TestReadConventionFilesReadsOnlyTrackedFilesNotNestedWorktrees(t *testing.T) {
	t.Parallel()
	repo, home := conventionsRepo(t)
	writeText(t, filepath.Join(repo, ".claude", "CLAUDE.md"), "tracked under .claude\n")
	writeText(t, filepath.Join(repo, "web", "CLAUDE.md"), "web rules\n@../.claude/worktrees/agent-1/docs/rules.md\n")
	gitRepo(t, repo)
	for _, wt := range []string{"agent-1", "agent-2"} {
		dir := filepath.Join(repo, ".claude", "worktrees", wt)
		writeText(t, filepath.Join(dir, "CLAUDE.md"), "a worktree's copy\n")
		writeText(t, filepath.Join(dir, "web", "CLAUDE.md"), "a worktree's web copy\n")
		writeText(t, filepath.Join(dir, "docs", "rules.md"), "a worktree's import\n")
		gitRepo(t, dir)
	}
	writeText(t, filepath.Join(repo, "scratch", "CLAUDE.md"), "untracked\n")

	files, err := ReadConventionFiles(t.Context(), repo, home)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"CLAUDE.md", ".claude/CLAUDE.md", "web/CLAUDE.md", "HOME/.claude/CLAUDE.md", "HOME/team/CLAUDE.md"}
	if paths := conventionPaths(files, home); !slices.Equal(paths, want) {
		t.Errorf("files = %v, want %v", paths, want)
	}
}

func TestReadConventionFilesNeedsAGitRepo(t *testing.T) {
	t.Parallel()
	if _, err := ReadConventionFiles(t.Context(), t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "git ls-files") {
		t.Errorf("err = %v, want git ls-files' failure", err)
	}
}

// Convention files too large for one prompt fail the plan before any turn,
// naming the files and their sizes, rather than the agent's "Prompt is too
// long".
func TestOversizedConventionsFailThePlanNamingTheFiles(t *testing.T) {
	t.Parallel()
	st, r := openStore(t)
	repo := t.TempDir()
	big := strings.Repeat("x", maxConventionBytes-100) + "\n"
	n := maxPromptChars/len(big) + 2
	for i := range n {
		writeText(t, filepath.Join(repo, fmt.Sprintf("svc%02d", i), "CLAUDE.md"), big)
	}
	writeText(t, filepath.Join(repo, "CLAUDE.md"), "# small\n")
	if _, err := WriteSurfaceMap(repo, SurfaceMap{Tickets: []string{"XY-12"}, Surfaces: sampleSurfaces[:1]}); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRunner{replies: []string{classify("neither", "S"), noConventions}}
	_, err := namingPlanner(t, st, r.ID, rt, repo, "", naming.Shapes{}).Plan(context.Background(), oneTicket())
	if !errors.Is(err, ErrPromptTooLarge) {
		t.Fatalf("err = %v, want ErrPromptTooLarge", err)
	}
	for _, want := range []string{fmt.Sprintf("%d CLAUDE.md files", n+1), fmt.Sprintf("svc00/CLAUDE.md (%d bytes)", len(big)), conventionsQuestion} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v\nwant it to name %q", err, want)
		}
	}
	if len(rt.reqs) != 1 {
		t.Errorf("%d turns, want only the classification: the oversized prompt is never sent", len(rt.reqs))
	}
}

func TestThePlanTakesEachShapeFromCLAUDEmdWithItsQuote(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo, home := conventionsRepo(t)
	reply := strings.ReplaceAll(allShapesReply, "HOME", home)
	rt := &fakeRunner{replies: []string{classify("neither", "S"), reply}}
	if _, err := WriteSurfaceMap(repo, SurfaceMap{Tickets: []string{"XY-12"}, Surfaces: sampleSurfaces[:1]}); err != nil {
		t.Fatal(err)
	}
	p, err := namingPlanner(t, st, r.ID, rt, repo, home, naming.Shapes{Branch: "pack/{KEY}"}).Plan(ctx, oneTicket())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	n := p.Naming
	if n == nil || n.Branch.From != "CLAUDE.md" || n.Branch.Template != "{type}/{KEY}-{slug}" || !strings.Contains(n.Branch.Quote, "Branches:") {
		t.Errorf("branch = %+v, want the repo's, quoted", n)
	}
	if n.Title.Template != "{type}({scope}): {KEY} {summary}" || n.Commit.From != filepath.Join(home, "team", "CLAUDE.md") {
		t.Errorf("naming = %+v", n)
	}
	e, _ := p.Ticket("XY-12")
	if e.Branch != "fix/XY-12-unlock-keeps-badge" || e.PRTitle != "fix(unlock): XY-12 Unlock keeps badge" {
		t.Errorf("XY-12 = %+v, want the CLAUDE.md shapes applied", e)
	}
	prompt := rt.reqs[1].Prompt
	for _, want := range []string{"Git & PR Conventions", teamClaude, "{slug}"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the architect's prompt lacks %q:\n%s", want, prompt)
		}
	}
	checkPlanSaved(t, st, r.ID, p)
}

func TestWithNoShapesInCLAUDEmdThePacksThenAfmsApply(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	writeText(t, filepath.Join(repo, "CLAUDE.md"), "# Rules\nWrite tests.\n")
	if _, err := WriteSurfaceMap(repo, SurfaceMap{Tickets: []string{"XY-12"}, Surfaces: sampleSurfaces[:1]}); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRunner{replies: []string{classify("neither", "S"), noConventions}}
	pack := naming.Shapes{Branch: "{type}/{KEY}-{slug}"}
	p, err := namingPlanner(t, st, r.ID, rt, repo, "", pack).Plan(ctx, oneTicket())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	n := p.Naming
	if n.Branch.From != FromPack || n.Title.From != FromAfm || n.Commit.From != FromAfm || n.Commit.Template != "" {
		t.Errorf("naming = %+v, want the pack's branch and afm's title and commit", n)
	}
	if got := n.Shapes(); got != pack {
		t.Errorf("shapes = %+v, want %+v", got, pack)
	}
	if e, _ := p.Ticket("XY-12"); e.Branch != "fix/XY-12-unlock-keeps-badge" || e.PRTitle != "fix(unlock): Unlock keeps badge (XY-12)" {
		t.Errorf("XY-12 = %+v", e)
	}
}

func TestWithNoCLAUDEmdTheArchitectIsNotAsked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	if _, err := WriteSurfaceMap(repo, SurfaceMap{Tickets: []string{"XY-12"}, Surfaces: sampleSurfaces[:1]}); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRunner{replies: []string{classify("neither", "S")}}
	p, err := namingPlanner(t, st, r.ID, rt, repo, t.TempDir(), naming.Shapes{}).Plan(ctx, oneTicket())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(rt.reqs) != 1 {
		t.Errorf("%d turns, want only the classification", len(rt.reqs))
	}
	if e, _ := p.Ticket("XY-12"); e.Branch != "afm/xy-12-fix-unlock-unlock-keeps-badge" {
		t.Errorf("XY-12 = %+v, want afm's branch", e)
	}
}

func TestAConventionsReplyThatCannotBeTrustedIsAskedAgain(t *testing.T) {
	t.Parallel()
	repo, home := conventionsRepo(t)
	files, err := ReadConventionFiles(t.Context(), repo, home)
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]string{
		"a quote not in the file": `{"branch": {"template": "{type}/{KEY}", "file": "CLAUDE.md", "quote": "branches are made up"}, "pr_title": {"template": ""}, "commit": {"template": ""}, "reason": "r"}`,
		"a file not read":         `{"branch": {"template": "{type}/{KEY}", "file": "OTHER.md", "quote": "Branches"}, "pr_title": {"template": ""}, "commit": {"template": ""}, "reason": "r"}`,
		"no quote":                `{"branch": {"template": "{type}/{KEY}", "file": "CLAUDE.md"}, "pr_title": {"template": ""}, "commit": {"template": ""}, "reason": "r"}`,
		"a branch with no key":    `{"branch": {"template": "{type}/{slug}", "file": "CLAUDE.md", "quote": "Branches"}, "pr_title": {"template": ""}, "commit": {"template": ""}, "reason": "r"}`,
		"an unknown field":        `{"branch": {"template": ""}, "pr_title": {"template": "{ticket}", "file": "CLAUDE.md", "quote": "PR titles"}, "commit": {"template": ""}, "reason": "r"}`,
		"no reason":               `{"branch": {"template": ""}, "pr_title": {"template": ""}, "commit": {"template": ""}}`,
	}
	for name, bad := range tests {
		t.Run(name, func(t *testing.T) {
			st, r := openStore(t)
			rt := &fakeRunner{replies: []string{bad, noConventions}}
			got, err := newArchitect(t, st, r.ID, rt).Conventions(context.Background(), files)
			if err != nil || len(rt.reqs) != 2 {
				t.Fatalf("Conventions = %+v, %v after %d turns, want the second reply", got, err, len(rt.reqs))
			}
			if got.Branch.Template != "" {
				t.Errorf("the refused reply was used: %+v", got)
			}
		})
	}
}

func TestAnArchitectThatCannotReadTheConventionsLeavesTheFallbacksAndSaysSo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo, home := conventionsRepo(t)
	if _, err := WriteSurfaceMap(repo, SurfaceMap{Tickets: []string{"XY-12"}, Surfaces: sampleSurfaces[:1]}); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRunner{replies: []string{classify("neither", "S"), "no", "still no"}}
	p, err := namingPlanner(t, st, r.ID, rt, repo, home, naming.Shapes{}).Plan(ctx, oneTicket())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if p.Naming.Branch.From != FromAfm || !strings.Contains(p.Naming.Note, "a person was asked") {
		t.Errorf("naming = %+v", p.Naming)
	}
}
