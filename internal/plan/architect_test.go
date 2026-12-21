package plan

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/store/storetest"
)

// fakeRunner stands in for the Claude CLI: it returns scripted replies in
// order and keeps every request.
type fakeRunner struct {
	replies []string
	err     error
	reqs    []runtime.Request
}

func (f *fakeRunner) Start(_ context.Context, req runtime.Request) (runtime.Result, error) {
	f.reqs = append(f.reqs, req)
	if f.err != nil {
		return runtime.Result{}, f.err
	}
	if len(f.replies) == 0 {
		return runtime.Result{Text: "no reply scripted"}, nil
	}
	text := f.replies[0]
	f.replies = f.replies[1:]
	return runtime.Result{SessionID: "s", Text: text}, nil
}

func openStore(t *testing.T) (*store.Store, store.Run) {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t)
	r, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "naresh", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	return st, r
}

func newArchitect(t *testing.T, st *store.Store, runID int64, rt Runner) *Architect {
	t.Helper()
	a, err := NewArchitect(rt, st, ArchitectConfig{RunID: runID, Dir: "/repo", Args: []string{"--x"}, Owner: "naresh"})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

var leaseQuestion = Question{
	Text:    "May BILL-13 hold a lease on billing.invoice-api?",
	Tickets: []string{"BILL-13"},
	Choices: []Choice{{Name: "answer", Options: []string{"grant", "refuse"}}},
}

func reply(answer, reason string) string {
	return `{"choices": {"answer": "` + answer + `"}, "reason": "` + reason + `"}`
}

func TestDecideIsAFreshTurnGivenBriefRecordsAndHubState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	seedHubState(t, st, r.ID)
	rt := &fakeRunner{replies: []string{reply("refuse", "BILL-12 holds it and the surface is not additive")}}
	a := newArchitect(t, st, r.ID, rt)

	ans, err := a.Decide(ctx, leaseQuestion)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if ans.Choices["answer"] != "refuse" {
		t.Errorf("answer = %v", ans.Choices)
	}
	if len(rt.reqs) != 1 {
		t.Fatalf("%d turns, want 1", len(rt.reqs))
	}
	req := rt.reqs[0]
	if req.SessionID != "" || req.Dir != "/repo" || !slices.Equal(req.Args, []string{"--x"}) ||
		req.Agent != (runtime.Agent{Role: hub.RoleArchitect}) {
		t.Errorf("request = %+v, want a fresh turn in the repo with the architect's args", req)
	}
	if !strings.Contains(req.Brief, "You are the architect") {
		t.Errorf("brief = %q", req.Brief)
	}
	for _, want := range []string{
		"Which surfaces does BILL-11 produce?", "BILL-11 is the only producer", // the earlier decision and its reason
		"billing.invoice-api held by BILL-12 under request 1", // leases held, by the request a ruling may name
		"building: BILL-12", "done: BILL-11", // tickets building and done
		"billing.invoice-api v2", // frozen contract versions
		leaseQuestion.Text, "answer: grant | refuse",
	} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, req.Prompt)
		}
	}
	if strings.Contains(req.Prompt, "BILL-99") {
		t.Errorf("prompt shows a released lease:\n%s", req.Prompt)
	}
	checkRecorded(t, st, r.ID, ans)
}

func checkRecorded(t *testing.T, st *store.Store, runID int64, ans Answer) {
	t.Helper()
	ds, _ := st.ListDecisions(context.Background(), runID)
	last := ds[len(ds)-1]
	if last.Kind != store.DecisionPlan || last.Question != leaseQuestion.Text || last.Answer != "answer=refuse" ||
		last.Reason != "BILL-12 holds it and the surface is not additive" || !slices.Equal(last.Tickets, []string{"BILL-13"}) {
		t.Errorf("recorded %+v", last)
	}
	if ans.Decision.ID != last.ID {
		t.Errorf("answer's decision %d, recorded %d", ans.Decision.ID, last.ID)
	}
}

func TestNextDecisionIsAFreshTurnThatSeesTheLast(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	rt := &fakeRunner{replies: []string{reply("refuse", "BILL-12 holds it"), reply("grant", "BILL-12 is done with it")}}
	a := newArchitect(t, st, r.ID, rt)
	for range 2 {
		if _, err := a.Decide(ctx, leaseQuestion); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(rt.reqs[0].Prompt, "(none yet)") {
		t.Errorf("first turn shows records:\n%s", rt.reqs[0].Prompt)
	}
	if rt.reqs[1].SessionID != "" || !strings.Contains(rt.reqs[1].Prompt, "BILL-12 holds it") {
		t.Errorf("second turn does not carry the first decision:\n%s", rt.reqs[1].Prompt)
	}
}

func seedHubState(t *testing.T, st *store.Store, runID int64) {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := st.RecordDecision(ctx, store.Decision{RunID: runID, Question: "Which surfaces does BILL-11 produce?",
		Answer: "billing.invoice-api=produces", Reason: "BILL-11 is the only producer", Tickets: []string{"BILL-11"}})
	must(err)
	must(st.SaveSurface(ctx, store.Surface{RunID: runID, Name: "billing.invoice-api", Paths: []string{"api/**"}}))
	must(st.SaveSurface(ctx, store.Surface{RunID: runID, Name: "db.migrations", Paths: []string{"migrations/**"}}))
	for range 2 {
		_, err = st.ProposeContract(ctx, runID, "billing.invoice-api", "builder-BILL-12", "v")
		must(err)
	}
	must(st.FreezeContract(ctx, runID, "billing.invoice-api", 2))
	l, err := st.RequestLease(ctx, store.Lease{RunID: runID, Surface: "billing.invoice-api", TicketKey: "BILL-12"})
	must(err)
	must(st.SetLeaseState(ctx, runID, l.ID, store.LeaseGranted, "ok"))
	old, err := st.RequestLease(ctx, store.Lease{RunID: runID, Surface: "db.migrations", TicketKey: "BILL-99"})
	must(err)
	must(st.SetLeaseState(ctx, runID, old.ID, store.LeaseReleased, "done"))
	must(st.SaveTicket(ctx, store.Ticket{RunID: runID, Key: "BILL-12", State: "building"}))
	must(st.SaveTicket(ctx, store.Ticket{RunID: runID, Key: "BILL-11", State: "done"}))
}

func TestDecideRetriesAnInvalidReplyOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	rt := &fakeRunner{replies: []string{"I would grant it.", reply("grant", "nothing else holds it")}}
	a := newArchitect(t, st, r.ID, rt)

	ans, err := a.Decide(ctx, leaseQuestion)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if ans.Choices["answer"] != "grant" || len(rt.reqs) != 2 {
		t.Fatalf("answer %v after %d turns, want grant after 2", ans.Choices, len(rt.reqs))
	}
	if rt.reqs[1].SessionID != "" || !strings.Contains(rt.reqs[1].Prompt, "could not be used") {
		t.Errorf("retry is not a fresh turn told what was wrong:\n%s", rt.reqs[1].Prompt)
	}
	if ds, _ := st.ListDecisions(ctx, r.ID); len(ds) != 1 {
		t.Errorf("%d decisions recorded, want 1", len(ds))
	}
}

func TestDecideAsksAPersonAfterTwoInvalidReplies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	rt := &fakeRunner{replies: []string{reply("maybe", "unsure"), "{not json"}}
	a := newArchitect(t, st, r.ID, rt)

	_, err := a.Decide(ctx, leaseQuestion)
	if !errors.Is(err, ErrNeedsPerson) {
		t.Fatalf("err = %v, want ErrNeedsPerson", err)
	}
	if len(rt.reqs) != 2 {
		t.Errorf("%d turns, want 2 (one retry)", len(rt.reqs))
	}
	if ds, _ := st.ListDecisions(ctx, r.ID); len(ds) != 0 {
		t.Errorf("an unusable reply was recorded as a decision: %+v", ds)
	}
	evs, _ := st.ListEvents(ctx, r.ID, 0)
	if len(evs) != 1 || evs[0].Kind != hub.EventAskHuman || evs[0].Subject != "naresh" {
		t.Fatalf("events = %+v, want one ask_human for naresh", evs)
	}
	var body struct {
		Agent string `json:"agent"`
		Args  struct {
			Question string `json:"question"`
			Owner    string `json:"owner"`
		} `json:"args"`
	}
	if err := json.Unmarshal([]byte(evs[0].Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.Agent != hub.RoleArchitect || body.Args.Owner != "naresh" || !strings.Contains(body.Args.Question, leaseQuestion.Text) {
		t.Errorf("question = %+v", body)
	}
}

func TestDecideRuntimeFailureIsNotAQuestion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	boom := errors.New("auth expired")
	rt := &fakeRunner{err: boom}
	_, err := newArchitect(t, st, r.ID, rt).Decide(ctx, leaseQuestion)
	if !errors.Is(err, boom) || errors.Is(err, ErrNeedsPerson) {
		t.Errorf("err = %v, want the runtime's error", err)
	}
	if evs, _ := st.ListEvents(ctx, r.ID, 0); len(evs) != 0 {
		t.Errorf("a question was filed for a runtime failure: %+v", evs)
	}
}

func TestCheckChoices(t *testing.T) {
	t.Parallel()
	q := Question{Text: "q", Choices: []Choice{
		{Name: "a", Options: []string{"x", "y"}},
		{Name: "b", Options: []string{"z"}},
	}}
	for name, tc := range map[string]struct {
		text string
		ok   bool
	}{
		"valid":             {`{"choices": {"a": "x", "b": "z"}, "reason": "r"}`, true},
		"fenced with prose": {"Here it is:\n```json\n{\"choices\": {\"a\": \"y\", \"b\": \"z\"}, \"reason\": \"r\"}\n```", true},
		"not json":          {"a is x", false},
		"no reason":         {`{"choices": {"a": "x", "b": "z"}}`, false},
		"missing choice":    {`{"choices": {"a": "x"}, "reason": "r"}`, false},
		"unknown choice":    {`{"choices": {"a": "x", "b": "z", "c": "x"}, "reason": "r"}`, false},
		"not offered":       {`{"choices": {"a": "w", "b": "z"}, "reason": "r"}`, false},
		"unknown field":     {`{"choices": {"a": "x", "b": "z"}, "reason": "r", "extra": 1}`, false},
		"two objects":       {`{"choices": {"a": "x", "b": "z"}, "reason": "r"} {}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := checkChoices(q, tc.text)
			if (err == nil) != tc.ok {
				t.Errorf("checkChoices(%q) err = %v, want ok %v", tc.text, err, tc.ok)
			}
		})
	}
}

func TestProposeSurfaces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	good := `{"surfaces": [{"name": "billing.invoice-api", "paths": ["api/**"], "contract": "docs/contracts/invoice.md"}], "reason": "BILL-12 adds the API that 13 and 14 call"}`
	rt := &fakeRunner{replies: []string{`{"surfaces": [{"name": "a", "paths": []}], "reason": "r"}`, good}}
	a := newArchitect(t, st, r.ID, rt)

	got, err := a.ProposeSurfaces(ctx, threeTickets())
	if err != nil {
		t.Fatalf("ProposeSurfaces: %v", err)
	}
	want := []Surface{{Name: "billing.invoice-api", Paths: []string{"api/**"}, Contract: "docs/contracts/invoice.md"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("surfaces = %+v", got)
	}
	if len(rt.reqs) != 2 || !strings.Contains(rt.reqs[0].Prompt, "BILL-12: Invoice API") {
		t.Errorf("%d turns; first prompt:\n%s", len(rt.reqs), rt.reqs[0].Prompt)
	}
	// A contract file goes where the repo keeps contracts, and in a repo
	// that keeps none afm's own layout is not suggested.
	if p := rt.reqs[0].Prompt; !strings.Contains(p, "where the repo's own conventions already keep contracts") ||
		!strings.Contains(p, "leave contract empty") || strings.Contains(p, "docs/contracts") {
		t.Errorf("first prompt does not keep contract files to the repo's conventions:\n%s", p)
	}
	ds, _ := st.ListDecisions(ctx, r.ID)
	if len(ds) != 1 || ds[0].Kind != store.DecisionPlan || ds[0].Answer != "billing.invoice-api" || ds[0].Reason == "" || len(ds[0].Tickets) != 3 {
		t.Errorf("decisions = %+v", ds)
	}
}

func TestCheckSurfaces(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"no name":       `{"surfaces": [{"name": "", "paths": ["a"]}], "reason": "r"}`,
		"no paths":      `{"surfaces": [{"name": "a", "paths": []}], "reason": "r"}`,
		"duplicate":     `{"surfaces": [{"name": "a", "paths": ["a"]}, {"name": "a", "paths": ["b"]}], "reason": "r"}`,
		"no reason":     `{"surfaces": [{"name": "a", "paths": ["a"]}]}`,
		"bad owner":     `{"surfaces": [{"name": "a", "paths": ["a"], "owner": "builder"}], "reason": "r"}`,
		"unknown field": `{"surfaces": [{"name": "a", "paths": ["a"], "colour": "red"}], "reason": "r"}`,
		"not json":      `surfaces: a`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := checkSurfaces(text); err == nil {
				t.Errorf("checkSurfaces(%q) = nil error", text)
			}
		})
	}
	s, reason, err := checkSurfaces(`{"surfaces": [], "reason": "nothing is shared"}`)
	if err != nil || len(s) != 0 || reason != "nothing is shared" {
		t.Errorf("no surfaces: %v %q %v", s, reason, err)
	}
}

// A prompt over the limit is never sent: the error names the question and
// its size, not the agent's "Prompt is too long".
func TestAnOversizedPromptIsNotSent(t *testing.T) {
	t.Parallel()
	st, r := openStore(t)
	rt := &fakeRunner{replies: []string{`{"choices": {"answer": "grant"}, "reason": "r"}`}}
	q := leaseQuestion
	q.Context = strings.Repeat("y", maxPromptChars)
	_, err := newArchitect(t, st, r.ID, rt).Decide(context.Background(), q)
	if !errors.Is(err, ErrPromptTooLarge) {
		t.Fatalf("err = %v, want ErrPromptTooLarge", err)
	}
	if !strings.Contains(err.Error(), leaseQuestion.Text) || !strings.Contains(err.Error(), "the question's text is") {
		t.Errorf("err = %v, want the question and its size named", err)
	}
	if len(rt.reqs) != 0 {
		t.Errorf("%d turns, want none", len(rt.reqs))
	}
}

func TestNewArchitectNeedsARun(t *testing.T) {
	t.Parallel()
	if _, err := NewArchitect(&fakeRunner{}, nil, ArchitectConfig{}); err == nil {
		t.Error("NewArchitect with no run = nil error")
	}
}
