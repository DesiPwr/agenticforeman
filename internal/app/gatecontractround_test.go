package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// dontAskAgent is a gate agent as the CLI runs it: it reads the frozen
// contract through the hub when its flags grant the tool, and otherwise
// reports the check as not run, as a denied agent does.
type dontAskAgent struct {
	t     *testing.T
	st    *store.Store
	runID int64
	read  []string // the roles that read the contract
}

func (a *dontAskAgent) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	granted := slices.Contains(allowedOf(req.Args), hub.ToolPrefix+"contract_get")
	if granted {
		s, err := hub.New(a.st, hub.Identity{RunID: a.runID, Role: req.Agent.Role, Agent: req.Agent.Name, Ticket: req.Agent.Ticket})
		if err != nil {
			return runtime.Result{}, err //nolint:wrapcheck // the test's own agent
		}
		if res := s.Call(ctx, "contract_get", json.RawMessage(`{"surface":"lookup"}`)); res.IsError || !strings.Contains(res.Text(), "field id") {
			a.t.Errorf("%s contract_get = %s", req.Agent.Role, res.Text())
		}
		a.read = append(a.read, req.Agent.Role)
	}
	if req.Agent.Role == hub.RoleQA {
		return runtime.Result{Text: "```afm-qa\n{\"findings\": []}\n```"}, nil
	}
	notRun := ""
	if !granted {
		notRun = `"not_run": "reading the frozen contract (the contract tool was denied)", `
	}
	return runtime.Result{Text: "```afm-review\n{\"marker\": \"REVIEW: OK\", " + notRun + "\"findings\": []}\n```"}, nil
}

func (a *dontAskAgent) Resume(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	return a.Start(ctx, req)
}

// frozenLookup is a run whose lookup surface has a frozen contract.
func frozenLookup(t *testing.T) (*store.Store, int64) {
	t.Helper()
	ctx := t.Context()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "n", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSurface(ctx, store.Surface{RunID: run.ID, Name: "lookup", Paths: []string{"api/"}}); err != nil {
		t.Fatal(err)
	}
	cv, err := st.ProposeContract(ctx, run.ID, "lookup", "builder-DEV-2", "field id")
	if err != nil {
		t.Fatal(err)
	}
	architect, err := hub.New(st, hub.Identity{RunID: run.ID, Role: hub.RoleArchitect, Agent: "architect"})
	if err != nil {
		t.Fatal(err)
	}
	freeze, err := json.Marshal(map[string]any{"surface": "lookup", "version": cv.Version})
	if err != nil {
		t.Fatal(err)
	}
	if res := architect.Call(ctx, "contract_freeze", freeze); res.IsError {
		t.Fatal(res.Text())
	}
	return st, run.ID
}

// A review round of a ticket with a frozen contract reads it, so nothing is
// left as not run for a person to decide.
func TestAReviewRoundReadsTheFrozenContract(t *testing.T) {
	t.Parallel()
	st, runID := frozenLookup(t)
	repo := gitRepo(t, "o/api", "origin")
	gitIn(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "one")
	agent := &dontAskAgent{t: t, st: st, runID: runID}
	o := cli.RunOptions{Checks: []string{"true"}, Base: "main", CheckTimeout: time.Minute, GateSkill: "rt:branch-review"}
	g, err := review.New(agent, gateConfig(o, nil, st, runID, discard()))
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.Run(t.Context(), review.Input{Key: "DEV-1", Criteria: "uses the contract", Dir: repo, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Passed || out.Incomplete != "" {
		t.Errorf("outcome = passed %v, not run %q; want a pass with nothing for a person", out.Passed, out.Incomplete)
	}
	if want := []string{hub.RoleQA, hub.RoleReviewer}; !slices.Equal(agent.read, want) {
		t.Errorf("the contract was read by %v, want %v", agent.read, want)
	}
}
