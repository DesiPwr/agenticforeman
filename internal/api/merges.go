package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// MergePR is one open afm pull request as Ready to merge shows it: its
// ticket, repo, number, link and title; its CI result on its head (passed,
// failed, running or none); afm's QA and review verdicts (passed, "N
// must-fix", or empty when the gate never ran) with the should-fix findings
// left for the pull request; whether GitHub says it may merge, and its
// mergeable state as GitHub words it. Ready says a Merge button is offered:
// approved, green, no must-fix finding and mergeable. Waits is what it
// waits on when not, and Doing what afm is doing about it (a fix round, a
// base merge), empty when nothing. FixesRed says it fixes red main: its CI
// passed on a head holding its red base's tip, so it may merge while every
// other pull request into that base is held. Order is its place
// in merge order, from 1, across the epic's runs: build order, with those
// that fix red main first. Line is its place in its repo's merge line
// where the run merges in order ("next in line", "waits its turn to merge
// (N ahead)", "waits on <ticket> (<its pull request as GitHub has it>),
// which stepped out of the merge line (<why>): <what it builds on>", or "stepped out of the merge line:
// <why>"), empty where pull requests merge in any order.
type MergePR struct {
	Ticket     string   `json:"ticket"`
	Title      string   `json:"title,omitempty"`
	Repo       string   `json:"repo"`
	RunID      int64    `json:"run_id"`
	PR         int      `json:"pr"`
	URL        string   `json:"url,omitempty"`
	CI         string   `json:"ci"`
	QA         string   `json:"qa,omitempty"`
	Review     string   `json:"review,omitempty"`
	ShouldFix  []string `json:"should_fix"`
	Mergeable  bool     `json:"mergeable"`
	MergeState string   `json:"merge_state,omitempty"`
	Ready      bool     `json:"ready"`
	Waits      []string `json:"waits"`
	Doing      string   `json:"doing,omitempty"`
	FixesRed   bool     `json:"fixes_red,omitempty"`
	MarksReady bool     `json:"marks_ready,omitempty"`
	Order      int      `json:"order"`
	Line       string   `json:"line,omitempty"`
	// AheadOfOrder says only its merge order holds it back: a ticket it
	// merges after has not merged. afm merge --ahead-of-order merges it.
	AheadOfOrder bool `json:"ahead_of_order,omitempty"`
	// Running is what afm runs on it now ("CI fix round 1", "a builder
	// turn or the review gate"), empty when nothing: it is not ready while
	// one runs, and afm merge --stop-running stops it first.
	Running string `json:"running,omitempty"`
	// Skipped names each producer a ready pull request's merge order does not
	// wait for and why, as afm merge says it; empty when none.
	Skipped []string `json:"skipped,omitempty"`
}

// EpicMerges is an epic's Ready to merge: every open afm pull request of
// its tickets across its repos, in merge order, and how many are ready.
// Stopped are the repos afm merges nothing into, but a pull request that
// fixes red main, because their base is red, each as "<repo>: <why>", naming the afm merge that turned it red.
// Cancelled are the repos whose base's CI was cancelled with no check
// failed, each as "<repo>: <why>" naming the cancelled checks; afm merges
// into them as on a green base.
// Repairs are afm's repairs of those red bases, each as "<repo>: <base> is
// red since <merge>, fix: <ticket>" (or where deciding on the fix stands),
// until the base is green. SteppedOut are the tickets of its repos' merge
// lines that stepped out of them, not in PRs, in build order.
type EpicMerges struct {
	Epic       string     `json:"epic"`
	PRs        []MergePR  `json:"prs"`
	Ready      int        `json:"ready"`
	Stopped    []string   `json:"stopped"`
	Cancelled  []string   `json:"cancelled,omitempty"`
	Repairs    []string   `json:"repairs"`
	SteppedOut []LineStep `json:"stepped_out,omitempty"`
}

// LineStep is a ticket that stepped out of its repo's merge line because
// it is not moving toward merge (held, stalled, blocked, not built yet,
// its CI failed or it waits on a decision), with why. A pull request
// behind it goes ahead unless it builds on it or touches what it holds.
// PR is 0 for a ticket with none yet.
type LineStep struct {
	Ticket string `json:"ticket"`
	Repo   string `json:"repo"`
	PR     int    `json:"pr,omitempty"`
	Why    string `json:"why"`
}

// InboxBaseRed is the inbox kind of the notice that a repo's base branch
// is red, so afm merges nothing into it until it is green again but a pull
// request that fixes red main.
const InboxBaseRed = "base_red"

// InboxBaseCancelled is the inbox kind of the notice that a repo's base
// branch's CI was cancelled with no check failed, naming the cancelled
// checks: afm does not call it red and merges into it as on a green base.
const InboxBaseCancelled = "base_cancelled"

// EpicMergeRequest merges one pull request of an epic. Confirm says the
// person confirmed it; without it nothing merges.
type EpicMergeRequest struct {
	Confirm bool   `json:"confirm"`
	By      string `json:"by,omitempty"`
}

// EpicMergeAllRequest merges an epic's ready pull requests: Tickets are
// those the person confirmed, merged one at a time in build order.
type EpicMergeAllRequest struct {
	Confirm bool     `json:"confirm"`
	Tickets []string `json:"tickets"`
	By      string   `json:"by,omitempty"`
}

// EpicMergeAll is what merging an epic's ready pull requests did: those
// merged in order, and the first that failed (empty when none did) with
// why. Left are the confirmed ones not tried after the failure.
type EpicMergeAll struct {
	Epic   string        `json:"epic"`
	Merged []MergeResult `json:"merged"`
	Failed string        `json:"failed,omitempty"`
	Reason string        `json:"reason,omitempty"`
	Left   []string      `json:"left"`
}

// EpicMerger is a Backend that can list and merge an epic's pull requests,
// and check one ticket's before `afm merge` asks to confirm. It is apart
// from Backend so that a server without GitHub still serves the rest. A
// pull request that is not ready wraps ErrConflict.
type EpicMerger interface {
	EpicMerges(ctx context.Context, epic string) (EpicMerges, error)
	MergeCheck(ctx context.Context, run RunRef, key, repo string) (MergePR, error)
	MergeEpicPR(ctx context.Context, epic, key string, o EpicMergeRequest) (MergeResult, error)
	MergeEpicReady(ctx context.Context, epic string, o EpicMergeAllRequest) (EpicMergeAll, error)
}

func (s *Server) mergeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /epics/{epic}/merges", s.epicMerges)
	mux.HandleFunc("POST /epics/{epic}/merges", s.mergeEpicReady)
	mux.HandleFunc("POST /epics/{epic}/merges/{key}", s.mergeEpicPR)
	mux.HandleFunc("GET /tickets/{key}/merge", s.mergeCheck)
}

// merger is the backend as an EpicMerger, or answers 404 and false.
func (s *Server) merger(w http.ResponseWriter) (EpicMerger, bool) {
	m, ok := s.b.(EpicMerger)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot merge pull requests: %w", ErrNotFound))
	}
	return m, ok
}

func (s *Server) epicMerges(w http.ResponseWriter, r *http.Request) {
	m, ok := s.merger(w)
	if !ok {
		return
	}
	list, err := m.EpicMerges(r.Context(), r.PathValue("epic"))
	list.PRs, list.Stopped, list.Repairs = orEmpty(list.PRs), orEmpty(list.Stopped), orEmpty(list.Repairs)
	for i := range list.PRs {
		list.PRs[i] = list.PRs[i].withLists()
	}
	s.answer(w, list, err)
}

func (s *Server) mergeCheck(w http.ResponseWriter, r *http.Request) {
	m, ok := s.merger(w)
	if !ok {
		return
	}
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		pr, err := m.MergeCheck(r.Context(), run, r.PathValue("key"), r.URL.Query().Get("github_repo"))
		s.answer(w, pr.withLists(), err)
	})
}

// refuseUnconfirmed answers 400 to a merge the person did not confirm.
func refuseUnconfirmed(w http.ResponseWriter, confirmed bool) bool {
	if confirmed {
		return false
	}
	writeJSON(w, http.StatusBadRequest, errorResponse{Error: "afm merges only what a person confirmed: confirm is not set"})
	return true
}

func (s *Server) mergeEpicPR(w http.ResponseWriter, r *http.Request) {
	var o EpicMergeRequest
	if !decode(w, r, &o) || refuseUnconfirmed(w, o.Confirm) {
		return
	}
	m, ok := s.merger(w)
	if !ok {
		return
	}
	o.By = who(r, o.By)
	res, err := m.MergeEpicPR(r.Context(), r.PathValue("epic"), r.PathValue("key"), o)
	s.answer(w, res, err)
}

func (s *Server) mergeEpicReady(w http.ResponseWriter, r *http.Request) {
	var o EpicMergeAllRequest
	if !decode(w, r, &o) || refuseUnconfirmed(w, o.Confirm && len(o.Tickets) > 0) {
		return
	}
	m, ok := s.merger(w)
	if !ok {
		return
	}
	o.By = who(r, o.By)
	res, err := m.MergeEpicReady(r.Context(), r.PathValue("epic"), o)
	res.Merged, res.Left = orEmpty(res.Merged), orEmpty(res.Left)
	s.answer(w, res, err)
}

func (p MergePR) withLists() MergePR {
	p.ShouldFix, p.Waits = orEmpty(p.ShouldFix), orEmpty(p.Waits)
	return p
}

// EpicMerges reads an epic's Ready to merge.
func (c *Client) EpicMerges(ctx context.Context, epic string) (EpicMerges, error) {
	var out EpicMerges
	return out, c.do(ctx, http.MethodGet, "/epics/"+url.PathEscape(epic)+"/merges", nil, nil, &out)
}

// MergeCheck reads whether a ticket's pull request is ready to merge, in
// the newest run with one (of repo, when given) or in run.
func (c *Client) MergeCheck(ctx context.Context, run RunRef, key, repo string) (MergePR, error) {
	q := runQuery(run)
	if repo != "" {
		q.Set("github_repo", repo)
	}
	var out MergePR
	return out, c.do(ctx, http.MethodGet, "/tickets/"+url.PathEscape(key)+"/merge", q, nil, &out)
}

// MergeEpicPR merges one confirmed pull request of an epic.
func (c *Client) MergeEpicPR(ctx context.Context, epic, key string, o EpicMergeRequest) (MergeResult, error) {
	var out MergeResult
	return out, c.do(ctx, http.MethodPost, "/epics/"+url.PathEscape(epic)+"/merges/"+url.PathEscape(key), nil, o, &out)
}

// MergeEpicReady merges an epic's confirmed ready pull requests in build
// order, stopping at the first that fails.
func (c *Client) MergeEpicReady(ctx context.Context, epic string, o EpicMergeAllRequest) (EpicMergeAll, error) {
	var out EpicMergeAll
	return out, c.do(ctx, http.MethodPost, "/epics/"+url.PathEscape(epic)+"/merges", nil, o, &out)
}
