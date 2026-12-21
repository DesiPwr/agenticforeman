//go:build epic

package epicflow

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// A two-repo epic of the shape that once stalled a real run goes from its
// requirements document to every ticket merged, with a person only
// answering the review's question and approving: the drafts, the plan and
// the merges.
func TestAnEpicGoesFromRequirementsToMergedPullRequests(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithTimeout(context.Background(), flowLimit)
	defer cancel()
	serveCtx, stopServer := context.WithCancel(context.Background())
	served := w.serve(serveCtx, t)
	defer func() {
		stopServer()
		select {
		case <-served:
		case <-time.After(30 * time.Second):
			t.Error("afm serve did not stop within 30s")
		}
	}()
	f := &flow{t: t, w: w, ctx: ctx}
	defer f.reportUnknownTurns()

	f.keepProject()
	f.startEpic()
	f.answerTheReviewQuestion()
	keys := f.approveTheDrafts()
	f.checkDescriptions(keys)
	f.planTheBuild()
	f.checkThePlanHasTheShape(keys)
	f.approveThePlanAndHangUp()
	f.mergeAsTheyAreReady(len(epicTickets) / 2)
	f.stopAndContinue()
	f.mergeAsTheyAreReady(len(epicTickets))
	f.checkEveryTicketMerged(keys)
	f.checkNoContractWaitLinked(keys)
}

// flow is one pass through the epic's flow, as a person drives it through
// the API.
type flow struct {
	t   *testing.T
	w   *world
	ctx context.Context
	run int64 // the epic's build run, once planned
}

func (f *flow) must(method, path string, in, out any) {
	f.t.Helper()
	if err := f.w.call(f.ctx, method, path, in, out); err != nil {
		f.t.Fatal(err)
	}
}

// keepProject keeps one project holding both repos, each with its base.
func (f *flow) keepProject() {
	f.t.Helper()
	f.must(http.MethodPost, "/projects", map[string]any{"name": "shop", "options": map[string]any{
		"GitHubRepo": apiRepo, "Repo": f.w.apiClone, "Base": apiBase, "Remote": "origin", "Team": "T",
		"Checks": []string{"true"}, "Poll": int64(200 * time.Millisecond), "CheckTimeout": int64(time.Minute),
		"TimeCap": int64(2 * time.Minute), "LoadCap": 1000.0, "MemoryFloorMB": 1, "CPUIdleFloor": 0.0001,
		"MaxSandbox": 20,
		"OtherRepos": []map[string]any{{"GitHubRepo": webRepo, "Repo": f.w.webClone, "Base": webBase, "Remote": "origin",
			"Name": "web", "Description": "The web app", "Stack": "ts"}},
	}}, nil)
}

func (f *flow) epic() api.Epic {
	f.t.Helper()
	var e api.Epic
	f.must(http.MethodGet, "/epics/"+epicKey, nil, &e)
	return e
}

// startEpic follows the requirements document, which takes it in and
// starts its review.
func (f *flow) startEpic() {
	f.t.Helper()
	f.must(http.MethodPost, "/epics", map[string]any{"epic": epicKey, "path": filepath.Join(f.w.apiClone, "docs", "orders.md")}, nil)
}

// answerTheReviewQuestion answers the one question the review asks, which
// restarts drafting.
func (f *flow) answerTheReviewQuestion() {
	f.t.Helper()
	var q api.PersonDecision
	f.waitFor("the review's question", func() (bool, error) {
		var e api.Epic
		if err := f.w.call(f.ctx, http.MethodGet, "/epics/"+epicKey, nil, &e); err != nil {
			return false, err
		}
		for _, d := range e.Questions {
			if d.State == "open" {
				q = d
				return true, nil
			}
		}
		return false, nil
	})
	if q.Question != question {
		f.t.Fatalf("the review asked %q, want %q", q.Question, question)
	}
	f.must(http.MethodPost, "/decisions/"+itoa(q.ID)+"/answer", map[string]any{"option": "1", "by": "pat"}, nil)
}

// approveTheDrafts approves every draft once drafting is done, which
// creates the tickets, and returns each draft's ticket by draft id.
func (f *flow) approveTheDrafts() map[string]string {
	f.t.Helper()
	f.waitFor("the drafts", func() (bool, error) {
		var e api.Epic
		if err := f.w.call(f.ctx, http.MethodGet, "/epics/"+epicKey, nil, &e); err != nil {
			return false, err
		}
		return len(e.Drafts) == len(epicTickets), nil
	})
	f.must(http.MethodPost, "/epics/"+epicKey+"/approve", map[string]any{"by": "pat"}, nil)
	keys := map[string]string{}
	f.waitFor("every draft created", func() (bool, error) {
		e := f.epic()
		for _, d := range e.Drafts {
			if d.Ticket == "" {
				return false, nil
			}
			keys[d.ID] = d.Ticket
		}
		return len(keys) == len(epicTickets), nil
	})
	return keys
}

// checkDescriptions checks each draft's description reached its ticket.
func (f *flow) checkDescriptions(keys map[string]string) {
	f.t.Helper()
	for _, et := range epicTickets {
		body := readTicket(f.t, f.w, keys[et.id])
		if !contains(body, descriptionOf(et)) {
			f.t.Errorf("%s (%s) lost its draft's description:\n%s", keys[et.id], et.title, body)
		}
	}
}
