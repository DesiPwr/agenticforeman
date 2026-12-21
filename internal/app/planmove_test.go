package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// keyedTracker gets the tickets it holds by key.
type keyedTracker map[string]tracker.Ticket

func (k keyedTracker) Get(_ context.Context, key string) (tracker.Ticket, error) {
	t, ok := k[key]
	if !ok {
		return tracker.Ticket{}, fmt.Errorf("no ticket %s", key)
	}
	return t, nil
}

var placedTickets = []tracker.Ticket{
	{Key: "BILL-12", Title: "Invoice API", Description: "Repo: o/r"},
	{Key: "WEB-1", Title: "Invoice page", Description: "Show invoices in src/pages/invoices.tsx."},
}

// placedPlan is a plan of o/r and o/web where WEB-1 has no Repo: line but
// names a file only o/web has.
func placedPlan(t *testing.T) (*store.Store, string, store.Run, plan.Plan, string) {
	t.Helper()
	return twoRepoPlanOf(t, placedTickets, nil)
}

// twoRepoPlanOf plans tickets in o/r and o/web, the architect first
// replying first, then giving each repo's surfaces and classifying
// BILL-12 and WEB-1.
func twoRepoPlanOf(t *testing.T, tickets []tracker.Ticket, first []string) (*store.Store, string, store.Run, plan.Plan, string) {
	t.Helper()
	ctx := context.Background()
	st, root := openAppStore(t)
	repo, web := t.TempDir(), t.TempDir()
	o := planOpts(t, repo)
	if err := os.MkdirAll(filepath.Join(web, "src", "pages"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(web, "src", "pages", "invoices.tsx"), []byte("export {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, web, "init", "-q")
	addOrigin(t, web, "o/web", "main")
	o.ProjectName = "billing"
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "o/web", Repo: web, Project: "web"}}
	rt := &scriptedRunner{replies: append(slices.Clone(first),
		`{"surfaces": [{"name": "api", "paths": ["api/**"], "contract": "docs/api.md"}], "reason": "r"}`,
		`{"surfaces": [{"name": "pages", "paths": ["src/**"]}], "reason": "r"}`,
		`{"choices": {"surface:api": "produces", "size": "M"}, "builds_on": [], "reason": "r"}`,
		`{"choices": {"surface:pages": "produces", "surface:o/r:api": "consumes", "size": "S"}, "builds_on": [], "reason": "r"}`,
	)}
	var out bytes.Buffer
	r, p, err := makePlan(ctx, st, o, planNames{pack: naming.Shapes{}}, &fakeLister{set: tracker.ReadySet{Ready: tickets}}, rt, &out)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	return st, root, r, p, out.String()
}

// Seen 3 Dec 2026: a multi-repo plan refused tickets with no Repo: line.
// Now each is placed, and the plan says where and why.
func TestMakePlanPlacesATicketWithNoRepoLine(t *testing.T) {
	t.Parallel()
	_, _, _, p, out := placedPlan(t)
	w, ok := p.Ticket("WEB-1")
	if !ok || w.Repo != "o/web" || !strings.Contains(w.RepoWhy, "src/pages/invoices.tsx") {
		t.Fatalf("WEB-1 = %+v (planned %v), want it in o/web for the file it names", w, ok)
	}
	for _, want := range []string{"Repos (approved with the plan):", "BILL-12: o/r (its Repo: line)", "WEB-1: o/web (names src/pages/invoices.tsx, which only o/web has)"} {
		if !strings.Contains(out, want) {
			t.Errorf("printed plan lacks %q:\n%s", want, out)
		}
	}
}

// The plan page moves a ticket to another repo before approving: it is
// classified again there, and the page shows where and who set it.
func TestThePlanPageMovesATicketToAnotherRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, root, r, _, _ := placedPlan(t)
	rt := &scriptedRunner{replies: []string{`{"choices": {"surface:pages": "consumes", "surface:o/r:api": "neither", "size": "S"}, "builds_on": [], "reason": "r"}`}}
	b := newBackend(st, backendConfig{StorePath: filepath.Join(root, "afm.db"),
		Tracker:   func() (ticketGetter, error) { return keyedTracker{"BILL-12": placedTickets[0]}, nil },
		Architect: func() (plan.Runner, error) { return rt, nil }})
	before, err := b.RunPlan(ctx, api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before.Repos, []string{"o/r", "o/web"}) {
		t.Errorf("plan page repos = %v, want both of the run's", before.Repos)
	}
	projects := map[string]string{"o/r": "billing", "o/web": "web"}
	if !maps.Equal(before.RepoProjects, projects) {
		t.Errorf("plan page repo projects = %v, want %v", before.RepoProjects, projects)
	}
	v, err := b.MovePlanTicket(ctx, api.RunRef(r.ID), "BILL-12", "o/web", "ann")
	if err != nil {
		t.Fatalf("MovePlanTicket: %v", err)
	}
	if !maps.Equal(v.RepoProjects, projects) {
		t.Errorf("after a move, repo projects = %v, want %v", v.RepoProjects, projects)
	}
	i := slices.IndexFunc(v.Tickets, func(pt api.PlanTicket) bool { return pt.Key == "BILL-12" })
	if i < 0 {
		t.Fatalf("BILL-12 is not on the plan page: %+v", v.Tickets)
	}
	if got := v.Tickets[i]; got.Repo != "o/web" || got.RepoWhy != "set by ann" || !slices.Equal(got.Consumes, []string{"pages"}) || len(got.Produces) != 0 {
		t.Errorf("BILL-12 = %+v, want it in o/web, set by ann, consuming pages", got)
	}
	if v.State != api.PlanWaiting {
		t.Errorf("plan state = %s, want it still waiting for approval", v.State)
	}
	if _, err := b.MovePlanTicket(ctx, api.RunRef(r.ID), "BILL-12", "o/elsewhere", "ann"); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("moving to a repo the run lacks: err = %v, want ErrInvalid", err)
	}
	if _, err := b.ApprovePlan(ctx, api.RunRef(r.ID), "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.MovePlanTicket(ctx, api.RunRef(r.ID), "BILL-12", "o/r", "ann"); !errors.Is(err, api.ErrConflict) {
		t.Errorf("moving a ticket of an approved plan: err = %v, want ErrConflict", err)
	}
}

// unplacedTickets add X-1, which names nothing either repo has, so the
// architect cannot place it and a person is asked.
var unplacedTickets = append(slices.Clone(placedTickets), tracker.Ticket{Key: "X-1", Title: "Tidy invoices", Description: "Make invoices better."})

const unsurePlace = `{"choices": {"repo": "o/r", "confidence": "unsure"}, "reason": "names nothing either repo has"}`

// unplacedBackend is a server over a plan holding X-1 for its repo, whose
// architect classifies X-1 in o/web, and X-1's repo question.
func unplacedBackend(t *testing.T) (*backend, store.Run, store.PersonDecision) {
	t.Helper()
	st, root, r, p, _ := twoRepoPlanOf(t, unplacedTickets, []string{unsurePlace})
	if _, held := p.Held("X-1"); !held {
		t.Fatalf("X-1 is not held: %+v", p)
	}
	ds, err := st.TicketPersonDecisions(context.Background(), "X-1")
	if err != nil || len(ds) != 1 {
		t.Fatalf("X-1 decisions = %+v, %v; want its repo question", ds, err)
	}
	rt := &scriptedRunner{replies: []string{`{"choices": {"surface:pages": "neither", "surface:o/r:api": "neither", "size": "S"}, "builds_on": [], "reason": "r"}`}}
	b := newBackend(st, backendConfig{StorePath: filepath.Join(root, "afm.db"),
		Tracker:   func() (ticketGetter, error) { return keyedTracker{"X-1": unplacedTickets[2]}, nil },
		Architect: func() (plan.Runner, error) { return rt, nil }})
	return b, r, ds[0]
}

// holdsX1 reports whether a run in the repos holds X-1 for a decision, as
// the scheduler reads them.
func holdsX1(t *testing.T, st *store.Store, runID int64) bool {
	t.Helper()
	ctx := context.Background()
	open, err := st.RepoOpenPersonDecisions(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	answered, err := st.RepoUnappliedPersonDecisions(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	_, held := decision.Holding(append(open, answered...), "X-1")
	return held
}

// A ticket held for its repo, placed on the plan page, is not held once
// the plan is approved: its question is closed.
func TestAPlanPageMoveFreesATicketHeldForItsRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, r, _ := unplacedBackend(t)
	if _, err := b.MovePlanTicket(ctx, api.RunRef(r.ID), "X-1", "o/web", "ann"); err != nil {
		t.Fatalf("MovePlanTicket: %v", err)
	}
	if _, err := b.ApprovePlan(ctx, api.RunRef(r.ID), "ann"); err != nil {
		t.Fatal(err)
	}
	v, err := b.RunPlan(ctx, api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(v.Tickets, func(pt api.PlanTicket) bool { return pt.Key == "X-1" && pt.Repo == "o/web" }) || len(v.Held) != 0 {
		t.Errorf("approved plan tickets %+v, held %+v; want X-1 planned in o/web and nothing held", v.Tickets, v.Held)
	}
	if holdsX1(t, b.st, r.ID) {
		t.Error("X-1 is still held for its repo question after approval")
	}
}

// Answering the repo question, in afm or on its tracker ticket, places
// the ticket in the waiting plan.
func TestAnAnsweredRepoQuestionPlacesTheTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, answer := range map[string]func(b *backend, d store.PersonDecision) error{
		"afm decide": func(b *backend, d store.PersonDecision) error {
			_, err := b.AnswerDecision(ctx, d.ID, api.AnswerOptions{Option: "o/web", By: "ann"})
			return err
		},
		"the tracker, read by the sweep": func(b *backend, d store.PersonDecision) error {
			if _, err := decision.Answer(ctx, b.st, d.ID, "2", "", "ann", "tracker XY-1"); err != nil {
				return err
			}
			return b.applyRepoAnswers(ctx)
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, r, d := unplacedBackend(t)
			if err := answer(b, d); err != nil {
				t.Fatalf("answer: %v", err)
			}
			p := loadPlan(t, b.st, r.ID)
			if e, ok := p.Ticket("X-1"); !ok || e.Repo != "o/web" || e.RepoWhy != "set by ann" {
				t.Errorf("X-1 = %+v (planned %v), want it in o/web, set by ann", e, ok)
			}
			if holdsX1(t, b.st, r.ID) {
				t.Error("X-1 is still held for its answered question")
			}
		})
	}
}
