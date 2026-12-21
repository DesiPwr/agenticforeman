package app

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// recordingRunner is a scriptedRunner that keeps each turn's request.
type recordingRunner struct {
	scriptedRunner
	reqs []runtime.Request
}

func (r *recordingRunner) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	r.reqs = append(r.reqs, req)
	return r.scriptedRunner.Start(ctx, req)
}

// A plan given the run's other repo plans its tickets there: a surface map
// in each clone, the architect reading both, and the web ticket consuming
// the API repo's contract.
func TestMakePlanPlansEveryRepoOfTheRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	repo, web := t.TempDir(), t.TempDir()
	o := planOpts(t, repo)
	gitIn(t, web, "init", "-q")
	addOrigin(t, web, "o/web", "main")
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "o/web", Repo: web}}
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{
		{Key: "BILL-12", Title: "Invoice API", Description: "Repo: o/r"},
		{Key: "WEB-1", Title: "Invoice page", Description: "Repo: o/web"},
	}}}
	rt := &recordingRunner{scriptedRunner: scriptedRunner{replies: []string{
		`{"surfaces": [{"name": "api", "paths": ["api/**"], "contract": "docs/api.md"}], "reason": "r"}`,
		`{"surfaces": [{"name": "pages", "paths": ["src/**"]}], "reason": "r"}`,
		`{"choices": {"surface:api": "produces", "size": "M"}, "builds_on": [], "reason": "r"}`,
		`{"choices": {"surface:pages": "produces", "surface:o/r:api": "consumes", "size": "S"}, "builds_on": [], "reason": "r"}`,
	}}}
	var out bytes.Buffer
	_, p, err := makePlan(ctx, st, o, planNames{pack: naming.Shapes{}}, tr, rt, &out)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	for _, dir := range []string{repo, web} {
		if maps, err := plan.ReadSurfaceMaps(dir); err != nil || len(maps) != 1 {
			t.Errorf("maps in %s = %+v, %v; want one", dir, maps, err)
		}
	}
	if w, _ := p.Ticket("WEB-1"); w.Repo != "o/web" || !slices.Equal(w.Consumes, []string{"o/r:api"}) {
		t.Errorf("WEB-1 = %+v, want it in o/web consuming o/r:api", w)
	}
	if len(rt.reqs) != 4 {
		t.Fatalf("%d turns, want 4", len(rt.reqs))
	}
	if req := rt.reqs[1]; req.Dir != web || !slices.Contains(req.Args, repo) {
		t.Errorf("o/web's surfaces turn ran in %s with %v; want o/web's clone, reading the run's own", req.Dir, req.Args)
	}
	if req := rt.reqs[0]; !slices.Contains(req.Args, web) {
		t.Errorf("o/r's surfaces turn has %v; want o/web's clone readable", req.Args)
	}
}

// Each lane names its branches, titles and commits in its own repo's
// shapes, approved with the plan; a plan saved before keeps the pack's.
func TestEachRepoTakesItsOwnApprovedShapes(t *testing.T) {
	t.Parallel()
	pack := naming.Shapes{Commit: "{KEY}: {summary}"}
	approved := plan.Plan{
		Naming:     &plan.Naming{Commit: plan.NameRule{Template: "{type}: {summary} ({KEY})"}},
		RepoNaming: map[string]plan.Naming{"o/web": {Commit: plan.NameRule{Template: "{KEY} {summary}"}}},
	}
	shapes := laneShapes(approved, pack)
	if got := shapes("o/web").Commit; got != "{KEY} {summary}" {
		t.Errorf("o/web's commit = %q, want its own", got)
	}
	if got := shapes("o/api").Commit; got != "{type}: {summary} ({KEY})" {
		t.Errorf("o/api's commit = %q, want the plan's", got)
	}
	if got := laneShapes(plan.Plan{}, pack)("o/web"); got != pack {
		t.Errorf("an old plan's shapes = %+v, want the pack's", got)
	}
}
