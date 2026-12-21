package app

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

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// intakeAgents stands in for the Claude Code CLI: each turn writes the
// output files its role is set to, into the intake directory its prompt
// names after "The intake directory is ".
// failOnce, when set for a role, fails that role's next turn, once.
type intakeAgents struct {
	writes   map[string]map[string]string
	reqs     []runtime.Request
	pack     pack.Pack
	failOnce map[string]error
}

func (f *intakeAgents) Start(_ context.Context, req runtime.Request) (runtime.Result, error) {
	f.reqs = append(f.reqs, req)
	if err := f.failOnce[req.Agent.Role]; err != nil {
		delete(f.failOnce, req.Agent.Role)
		return runtime.Result{}, err
	}
	_, rest, _ := strings.Cut(req.Prompt, "The intake directory is ")
	dir, _, _ := strings.Cut(rest, ". ")
	for name, text := range f.writes[req.Agent.Role] {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			return runtime.Result{}, fmt.Errorf("write %s: %w", name, err)
		}
	}
	return runtime.Result{}, nil
}

func draftWrites(clause string) map[string]map[string]string {
	return map[string]map[string]string{
		intake.RoleReview: {intake.QuestionsFile: `{"answered": [], "questions": []}`},
		intake.RoleDraft: {
			intake.DraftsFile: `{"tickets": [{"id": "T1", "title": "Totals", "kind": "consumer", "repo": "web", "size": "M", "criteria": ["Sums lines"], "clauses": ["` + clause + `"]}]}`,
			intake.LedgerFile: `{"clauses": [{"clause": "` + clause + `", "status": "carried", "tickets": ["T1"]},
				{"clause": "prd-billing@v1.3#4.2.1.s2", "status": "nothing_to_build", "reason": "already true"}]}`,
		},
	}
}

func draftBackend(t *testing.T, agents *intakeAgents, p pack.Pack) (*backend, int64) {
	t.Helper()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	b := newBackend(st, backendConfig{StorePath: filepath.Join(t.TempDir(), "afm.db"), Pack: p,
		IntakeRuntime: func(p pack.Pack) (intake.Runner, error) { agents.pack = p; return agents, nil }})
	d, err := b.Intake(context.Background(), api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billingPRD})
	if err != nil {
		t.Fatal(err)
	}
	return b, d.ID
}

// With no pack, intake drafts end to end on the built-in prompts.
func TestBackendIntakeDraftBuiltIn(t *testing.T) {
	t.Parallel()
	agents := &intakeAgents{writes: draftWrites("prd-billing@v1.3#4.2.1.s1")}
	b, id := draftBackend(t, agents, pack.Pack{})
	repo := t.TempDir()
	d, err := draftNow(context.Background(), b, id, api.IntakeDraftRequest{Repo: repo})
	if err != nil {
		t.Fatalf("IntakeDraft: %v", err)
	}
	if d.ID != id || len(d.Drafts.Tickets) != 1 || len(d.Ledger.Clauses) != 2 || !strings.HasPrefix(d.Dir, filepath.Dir(b.cfg.StorePath)) {
		t.Errorf("draft = %+v", d)
	}
	if len(agents.reqs) != 2 || agents.reqs[0].Dir != repo || strings.HasPrefix(agents.reqs[0].Prompt, "/") || strings.HasPrefix(agents.reqs[1].Prompt, "/") {
		t.Errorf("requests = %+v, want two built-in turns in the repo", agents.reqs)
	}
}

// A pack's [intake] skills are passed through to the runtime by name.
func TestBackendIntakeDraftUsesThePacksSkills(t *testing.T) {
	t.Parallel()
	agents := &intakeAgents{writes: draftWrites("prd-billing@v1.3#4.2.1.s1")}
	p := pack.Pack{Dir: "/packs/team", Tracker: pack.Tracker{Kind: pack.KindLinear}, Intake: pack.Intake{Draft: "team:ticket-drafting"}}
	b, id := draftBackend(t, agents, p)
	if _, err := draftNow(context.Background(), b, id, api.IntakeDraftRequest{Repo: t.TempDir()}); err != nil {
		t.Fatalf("IntakeDraft: %v", err)
	}
	if agents.pack.Dir != "/packs/team" || strings.HasPrefix(agents.reqs[0].Prompt, "/") || !strings.HasPrefix(agents.reqs[1].Prompt, "/team:ticket-drafting ") {
		t.Errorf("pack %q, prompts %q and %q; want review built in, draft the pack's skill", agents.pack.Dir, agents.reqs[0].Prompt, agents.reqs[1].Prompt)
	}
}

func TestBackendIntakeDraftRefuses(t *testing.T) {
	t.Parallel()
	// The ledger names a clause the document does not have.
	agents := &intakeAgents{writes: draftWrites("prd-billing@v1.3#9.s1")}
	b, id := draftBackend(t, agents, pack.Pack{})
	_, err := draftNow(context.Background(), b, id, api.IntakeDraftRequest{Repo: t.TempDir()})
	if !errors.Is(err, api.ErrInvalid) || !errors.Is(err, intake.ErrMalformed) || !strings.Contains(err.Error(), "prd-billing@v1.3#9.s1") {
		t.Errorf("err = %v, want ErrInvalid naming the unknown clause", err)
	}
	if _, err := draftNow(context.Background(), b, id+7, api.IntakeDraftRequest{Repo: t.TempDir()}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("unknown intake: %v, want ErrNotFound", err)
	}
}

// An intake records the repo it was reviewed against: a later draft with
// no repo uses it, and a repo given replaces it for that intake.
func TestBackendIntakeDraftRemembersTheRepo(t *testing.T) {
	t.Parallel()
	agents := &intakeAgents{writes: draftWrites("prd-billing@v1.3#4.2.1.s1")}
	b, id := draftBackend(t, agents, pack.Pack{})
	ctx := context.Background()
	if _, err := draftNow(ctx, b, id, api.IntakeDraftRequest{}); !errors.Is(err, api.ErrInvalid) || !strings.Contains(err.Error(), "--repo") {
		t.Fatalf("draft with no repo recorded: %v; want ErrInvalid asking for --repo", err)
	}
	first, second := t.TempDir(), t.TempDir()
	if _, err := draftNow(ctx, b, id, api.IntakeDraftRequest{Repo: first}); err != nil {
		t.Fatalf("first draft: %v", err)
	}
	if st, err := b.IntakeStatus(ctx, id); err != nil || st.Repo != first || len(st.Repos) != 0 {
		t.Errorf("status = %+v, %v; want repo %s recorded and no choices", st, err, first)
	}
	if _, err := draftNow(ctx, b, id, api.IntakeDraftRequest{}); err != nil {
		t.Fatalf("second draft with no repo: %v", err)
	}
	if got := agents.reqs[len(agents.reqs)-1].Dir; got != first {
		t.Errorf("second draft ran in %q; want the first one's repo %q", got, first)
	}
	if _, err := draftNow(ctx, b, id, api.IntakeDraftRequest{Repo: second}); err != nil {
		t.Fatalf("draft with another repo: %v", err)
	}
	if got := agents.reqs[len(agents.reqs)-1].Dir; got != second {
		t.Errorf("draft ran in %q; want the repo given, %q", got, second)
	}
	if d, err := b.st.GetIntake(ctx, id); err != nil || d.Repo != second {
		t.Errorf("recorded repo = %q, %v; want %q to replace it", d.Repo, err, second)
	}
}

// With no repo recorded, the status offers the pack's stack recipes' repos,
// each with the folder a kept project has it in, when one does.
func TestIntakeStatusOffersTheRecipesRepos(t *testing.T) {
	t.Parallel()
	p := pack.Pack{Tracker: pack.Tracker{Kind: pack.KindLinear}, Stacks: []pack.Recipe{{Name: "api", Repo: "acme/api"}, {Name: "web", Repo: "acme/web"}}}
	b, id := draftBackend(t, &intakeAgents{}, p)
	ctx := context.Background()
	opts, err := json.Marshal(api.RunOptions{GitHubRepo: "ACME/web", Repo: "/src/web"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.st.CreateProject(ctx, store.Project{Name: "web", Options: string(opts)}); err != nil {
		t.Fatal(err)
	}
	st, err := b.IntakeStatus(ctx, id)
	want := []api.RepoChoice{{Recipe: "api", GitHub: "acme/api"}, {Recipe: "web", GitHub: "acme/web", Dir: "/src/web"}}
	if err != nil || st.Repo != "" || !slices.Equal(st.Repos, want) {
		t.Errorf("status = %+v, %v; want no repo and choices %+v", st, err, want)
	}
}
