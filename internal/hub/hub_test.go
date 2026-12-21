package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fixture is a real store with one run and one surface, and a server per
// role on it.
type fixture struct {
	st   *store.Store
	run  store.Run
	path string // the database file, for a test that breaks it on purpose
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	for _, sf := range []store.Surface{
		{RunID: run.ID, Name: "invoice-api", Paths: []string{"api/"}},
		{RunID: run.ID, Name: "migrations", Paths: []string{"db/"}, Owner: RoleDB},
	} {
		if err := st.SaveSurface(ctx, sf); err != nil {
			t.Fatalf("SaveSurface: %v", err)
		}
	}
	return fixture{st: st, run: run, path: path}
}

func (f fixture) server(t *testing.T, role, agent, ticket string) *Server {
	t.Helper()
	s, err := New(f.st, Identity{RunID: f.run.ID, Role: role, Agent: agent, Ticket: ticket})
	if err != nil {
		t.Fatalf("New(%s): %v", role, err)
	}
	return s
}

func (f fixture) events(t *testing.T) []store.Event {
	t.Helper()
	ev, err := f.st.ListEvents(context.Background(), f.run.ID, 0)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	return ev
}

// call runs one tool with args given as a JSON object and fails the test if
// the result is an error.
func call(t *testing.T, s *Server, name, args string) string {
	t.Helper()
	res := s.Call(context.Background(), name, json.RawMessage(args))
	if res.IsError {
		t.Fatalf("%s(%s) failed: %s", name, args, res.Text())
	}
	return res.Text()
}

func callFails(t *testing.T, s *Server, name, args, want string) {
	t.Helper()
	res := s.Call(context.Background(), name, json.RawMessage(args))
	if !res.IsError {
		t.Fatalf("%s(%s) = %s, want an error", name, args, res.Text())
	}
	if !strings.Contains(res.Text(), want) {
		t.Errorf("%s(%s) error = %q, want it to mention %q", name, args, res.Text(), want)
	}
}

func TestNewRefusesBadIdentity(t *testing.T) {
	f := newFixture(t)
	cases := []Identity{
		{RunID: f.run.ID, Role: "intern", Agent: "x"},
		{RunID: f.run.ID, Role: RoleBuilder},
		{RunID: 0, Role: RoleBuilder, Agent: "x"},
	}
	for _, id := range cases {
		if _, err := New(f.st, id); err == nil {
			t.Errorf("New(%+v) succeeded, want an error", id)
		}
	}
}

// The store refuses a token for a role the hub does not serve, so the two
// lists must be the same.
func TestRolesMatchTheStore(t *testing.T) {
	want := []string{RoleArchitect, RoleBuilder, RoleDB, RoleQA, RoleReviewer}
	if got := store.HubRoles(); !slices.Equal(got, want) {
		t.Errorf("store.HubRoles() = %v, want the hub's roles %v", got, want)
	}
}

func TestToolsAreFilteredByRole(t *testing.T) {
	f := newFixture(t)
	all := []string{"send", "inbox", "ack", "report", "contract_get", "task_create", "task_update", "task_list"}
	cases := []struct {
		role  string
		extra []string
	}{
		{RoleArchitect, []string{"contract_freeze", "contract_refuse", "contract_change_decide", "grant", "decide", "ask_human", "ask_person", "ticket_request"}},
		{RoleBuilder, []string{"claim", "release", "contract_propose", "contract_change", "ticket_request", "stack_test", "run_check", "pr_section", "ci_log"}},
		{RoleDB, []string{"claim", "release", "grant", "ask_person"}},
		{RoleQA, []string{"stack_test"}},
		{RoleReviewer, []string{"stack_test"}},
	}
	for _, c := range cases {
		t.Run(c.role, func(t *testing.T) {
			var got []string
			for _, tool := range f.server(t, c.role, c.role+"-1", "").Tools() {
				got = append(got, tool.Name)
			}
			want := append(slices.Clone(all), c.extra...)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("tools for %s = %v, want %v", c.role, got, want)
			}
		})
	}
}

func TestBuilderCannotFreezeContract(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	call(t, builder, "contract_propose", `{"surface":"invoice-api","text":"GET /invoices"}`)

	callFails(t, builder, "contract_freeze", `{"surface":"invoice-api","version":1}`, "refused")

	if _, err := f.st.FrozenContract(ctx, f.run.ID, "invoice-api"); err == nil {
		t.Error("the builder's refused freeze froze the contract")
	}
	ev := f.events(t)
	last := decodeCall(t, ev[len(ev)-1])
	if last.Tool != "contract_freeze" || last.Outcome != OutcomeRefused || last.Role != RoleBuilder {
		t.Errorf("last event = %+v, want a refused contract_freeze by a builder", last)
	}
}

func TestUnknownToolIsRefusedAndLogged(t *testing.T) {
	f := newFixture(t)
	callFails(t, f.server(t, RoleArchitect, "architect", ""), "merge", `{}`, "unknown tool")
	ev := f.events(t)
	if len(ev) != 1 || decodeCall(t, ev[0]).Outcome != OutcomeRefused {
		t.Errorf("events = %+v, want one refused call", ev)
	}
}

func TestEveryCallIsLogged(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	call(t, builder, "inbox", `{}`)
	callFails(t, builder, "send", `{"to":"architect"}`, "body")
	callFails(t, builder, "send", `not json`, "arguments")
	callFails(t, builder, "decide", `{"question":"q","answer":"a"}`, "refused")

	ev := f.events(t)
	want := []struct{ tool, outcome string }{
		{"inbox", OutcomeOK}, {"send", OutcomeError}, {"send", OutcomeError}, {"decide", OutcomeRefused},
	}
	if len(ev) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(ev), len(want), ev)
	}
	for i, w := range want {
		got := decodeCall(t, ev[i])
		if ev[i].Kind != EventToolCall || ev[i].Subject != w.tool || got.Outcome != w.outcome {
			t.Errorf("event %d = %s %s %+v, want %s %s", i, ev[i].Kind, ev[i].Subject, got, w.tool, w.outcome)
		}
		if got.Agent != "builder-DEV-1" || got.Ticket != "DEV-1" {
			t.Errorf("event %d caller = %+v, want builder-DEV-1 on DEV-1", i, got)
		}
	}
	if got := decodeCall(t, ev[1]); got.Detail == "" || string(got.Args) != `{"to":"architect"}` {
		t.Errorf("failed send event = %+v, want its args and why it failed", got)
	}
	if got := decodeCall(t, ev[2]); got.Args != nil {
		t.Errorf("unparseable args were logged as %s, want them dropped", got.Args)
	}
}

func decodeCall(t *testing.T, e store.Event) CallRecord {
	t.Helper()
	var c CallRecord
	if err := json.Unmarshal([]byte(e.Body), &c); err != nil {
		t.Fatalf("event %d body %q: %v", e.ID, e.Body, err)
	}
	return c
}

func TestMessages(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")

	call(t, architect, "send", `{"to":"builder-DEV-1","body":"use v2","kind":"blocking"}`)
	call(t, architect, "send", `{"to":"builder","body":"to every builder"}`)
	callFails(t, architect, "send", `{"to":"builder","body":"x","kind":"shout"}`, "kind")

	got := call(t, builder, "inbox", `{}`)
	for _, want := range []string{"use v2", "blocking", "to every builder", `"from":"architect"`} {
		if !strings.Contains(got, want) {
			t.Errorf("inbox = %s, want it to contain %q", got, want)
		}
	}
	// Reading hands a blocking message over but does not handle it: it stays
	// until the agent acknowledges it with ack.
	again := call(t, builder, "inbox", `{}`)
	if strings.Contains(again, "to every builder") || !strings.Contains(again, "use v2") {
		t.Errorf("second inbox = %s, want the info message gone and the blocking one kept", again)
	}
}

func TestReportAskHumanAndTicketRequestBecomeEvents(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")

	call(t, builder, "report", `{"status":"done","summary":"built it"}`)
	callFails(t, builder, "report", `{"status":"sleeping","summary":"x"}`, "status")
	call(t, architect, "ask_human", `{"question":"Which currency?","owner":"po"}`)
	call(t, builder, "ticket_request", `{"summary":"Add refunds API","description":"needed by DEV-1","blocks":["DEV-1"],"criteria":["A refund posts"]}`)

	kinds := map[string]store.Event{}
	for _, e := range f.events(t) {
		kinds[e.Kind] = e
	}
	if e := kinds[EventReport]; e.Subject != "DEV-1" || !strings.Contains(e.Body, "built it") {
		t.Errorf("report event = %+v", e)
	}
	if e := kinds[EventAskHuman]; e.Subject != "po" || !strings.Contains(e.Body, "Which currency?") {
		t.Errorf("ask_human event = %+v", e)
	}
	if e := kinds[EventTicketRequest]; e.Subject != "DEV-1" || !strings.Contains(e.Body, "Add refunds API") {
		t.Errorf("ticket_request event = %+v", e)
	}
}

// the builder's ticket_request tool describes which way a moved
// criterion runs and a person's step, and the request keeps both.
func TestATicketRequestCarriesItsOrderAndPersonStep(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-XY-4687", "XY-4687")
	var tool Tool
	for _, tl := range builder.Tools() {
		if tl.Name == "ticket_request" {
			tool = tl
		}
	}
	text, err := json.Marshal(tool)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"order"`, `"person_step"`, "before", "after", "neither", "no code"} {
		if !strings.Contains(string(text), want) {
			t.Errorf("ticket_request tool = %s, want it to describe %s", text, want)
		}
	}
	call(t, builder, "ticket_request", `{"summary":"Run it on staging","criteria":["It ran"],"order":"after","person_step":true,"proposed_by":"qa"}`)
	open, err := f.st.OpenPersonDecisions(context.Background())
	if err != nil || len(open) != 1 {
		t.Fatalf("open decisions = %+v, %v", open, err)
	}
	r, err := decision.RequestOf(context.Background(), f.st, open[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Order != decision.OrderAfter || !r.PersonStep {
		t.Errorf("request = order %q, person step %v; want after and true", r.Order, r.PersonStep)
	}
}

// A builder's request for a consumer keeps the tickets that block it,
// such as its producer's earlier request, so afm links the pair.
func TestATicketRequestKeepsItsBlockers(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-XY-4687", "XY-4687")
	call(t, builder, "ticket_request", `{"summary":"Consumer","blocked_by":["47","XY-4600"],"proposed_by":"qa","criteria":["It reads the feed"]}`)
	open, err := f.st.OpenPersonDecisions(context.Background())
	if err != nil || len(open) != 1 {
		t.Fatalf("open decisions = %+v, %v", open, err)
	}
	r, err := decision.RequestOf(context.Background(), f.st, open[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.BlockedBy, []string{"47", "XY-4600"}) {
		t.Errorf("blocked by = %v, want 47 and XY-4600", r.BlockedBy)
	}
	if !slices.Equal(r.Criteria, []string{"It reads the feed"}) {
		t.Errorf("criteria = %v, want the request's", r.Criteria)
	}
}

// A request that moves criteria
// to the ticket an earlier request filed, named by that request's decision
// number, names the filed ticket by its key once it exists.
func TestATicketRequestNamesTheTicketItMovesToByItsKey(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	filed := f.request(t, decision.Request{Ticket: "XY-4743", Summary: "Producer", Criteria: []string{"It produces"}})
	pending := f.request(t, decision.Request{Ticket: "XY-4743", Summary: "Other", Criteria: []string{"It also works"}})
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: decision.EventApplied, Subject: "XY-4743",
		Body: fmt.Sprintf(`{"decision_id":%d,"ticket":"XY-4743","step":"filed","filed":"XY-4745"}`, filed)}); err != nil {
		t.Fatal(err)
	}
	builder := f.server(t, RoleBuilder, "builder-XY-4743", "XY-4743")
	f.answerKeys(t, builder)
	got := call(t, builder, "ticket_request", fmt.Sprintf(`{"summary":"Move the producer criterion","criterion":"A chargeback shows on every statement it covers",`+
		`"move_to":["%d","%d"],"proposed_by":"qa"}`, filed, pending))
	d := f.resultDecision(t, got)
	r, err := decision.RequestOf(ctx, f.st, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The pending request filed no ticket yet, so it stays a decision
	// number, which the scheduler names by its key once it is filed.
	if want := []string{"XY-4745", fmt.Sprint(pending)}; !slices.Equal(r.MoveTo, want) {
		t.Errorf("move to = %v, want %v", r.MoveTo, want)
	}
	if q := d.Question; !strings.Contains(q, "to XY-4745, the ticket decision") || strings.Contains(q, fmt.Sprintf("to %d", filed)) {
		t.Errorf("question = %q, want it to name XY-4745, not decision %d", q, filed)
	}
	if !slices.Equal(d.Tickets, []string{"XY-4743", "XY-4745"}) {
		t.Errorf("tickets = %v, want tracker keys alone", d.Tickets)
	}
}

// A builder asked to move a criterion "to 69", decision 69 being a
// question's, and the operator was asked twice. A move naming a decision that files no ticket
// is refused back to the builder with why, and no one is asked.
func TestAMoveToADecisionThatIsNoTicketIsRefused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	q, err := decision.File(ctx, f.st, store.PersonDecision{RunID: f.run.ID, Asker: "architect", Question: "File a question ticket for XY-4876?",
		Tickets: []string{"XY-4876"}, Options: []string{"File it", "Do not"}, Recommended: 1, Reason: "it needs an answer"})
	if err != nil {
		t.Fatal(err)
	}
	builder := f.server(t, RoleBuilder, "builder-XY-4876", "XY-4876")
	f.answerKeys(t, builder)
	callFails(t, builder, "ticket_request", fmt.Sprintf(`{"summary":"Move it","criterion":"It works","move_to":["%d"]}`, q.ID),
		fmt.Sprintf("decision %d is not a ticket request", q.ID))
	f.assertNothingOffered(t, q.ID)
}

// A move to a key the tracker cannot read is refused with the tracker's
// reason, read by the conductor, and no one is asked.
func TestAMoveToAnUnreadableKeyIsRefused(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-XY-4876", "XY-4876")
	f.answerKeys(t, builder, decision.UnreadableKey{Key: "XY-9999", Why: "not found"})
	callFails(t, builder, "ticket_request", `{"summary":"Move it","criterion":"It works","move_to":["XY-4080","XY-9999"]}`,
		"move_to names XY-9999, which the tracker cannot read: not found")
	f.assertNothingOffered(t, 0)
}

// With no conductor to read the keys, the request is refused, never
// offered unchecked.
func TestAMoveNobodyChecksIsRefused(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-XY-4876", "XY-4876")
	builder.checkPoll, builder.keysWait = 5*time.Millisecond, 50*time.Millisecond
	callFails(t, builder, "ticket_request", `{"summary":"Move it","criterion":"It works","move_to":["XY-4080"]}`, "did not check")
	f.assertNothingOffered(t, 0)
}

// request files r as a builder's ticket request of the run.
func (f fixture) request(t *testing.T, r decision.Request) int64 {
	t.Helper()
	d, err := decision.FileRequest(context.Background(), f.st, f.run.ID, r)
	if err != nil {
		t.Fatal(err)
	}
	return d.ID
}

// answerKeys answers s's key checks as the conductor does: unreadable are
// the keys the tracker cannot read; any other reads.
func (f fixture) answerKeys(t *testing.T, s *Server, unreadable ...decision.UnreadableKey) {
	t.Helper()
	s.checkPoll = 5 * time.Millisecond
	s.keysWaiting = func(id int64) {
		if err := decision.AnswerKeys(context.Background(), f.st, f.run.ID, decision.KeysRead{Asked: id, Unreadable: unreadable}); err != nil {
			t.Error(err)
		}
	}
}

// resultDecision is the open decision a ticket_request result names.
func (f fixture) resultDecision(t *testing.T, result string) store.PersonDecision {
	t.Helper()
	var got filedRequest
	if err := json.Unmarshal([]byte(result), &got); err != nil || got.Decision == 0 {
		t.Fatalf("result %s names no decision: %v", result, err)
	}
	d, err := f.st.PersonDecisionByID(context.Background(), got.Decision)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// assertNothingOffered fails if a ticket request was queued, or a decision
// other than except is open.
func (f fixture) assertNothingOffered(t *testing.T, except int64) {
	t.Helper()
	for _, e := range f.events(t) {
		if e.Kind == EventTicketRequest {
			t.Errorf("queued %+v, want nothing", e)
		}
	}
	open, err := f.st.OpenPersonDecisions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range open {
		if d.ID != except {
			t.Errorf("offered %+v, want nothing put to the operator", d)
		}
	}
}

// A builder's request for a new ticket that states no criteria is refused
// with that reason, and nothing is queued or offered.
func TestABuildersRequestWithNoCriteriaIsRefused(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-XY-4687", "XY-4687")
	callFails(t, builder, "ticket_request", `{"summary":"Consumer","description":"reads the feed"}`, "acceptance criteria")
	for _, e := range f.events(t) {
		if e.Kind == EventTicketRequest {
			t.Errorf("queued %+v, want nothing", e)
		}
	}
	if open, err := f.st.OpenPersonDecisions(context.Background()); err != nil || len(open) != 0 {
		t.Errorf("open decisions = %+v, %v; want none", open, err)
	}
}

// A builder's ticket request is put to a person at once as a decision, with
// the request's text, the tickets it touches and the ticket held on it.
func TestBuildersTicketRequestBecomesADecision(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-XY-4073", "XY-4073")
	f.answerKeys(t, builder)
	got := call(t, builder, "ticket_request", `{"summary":"Move the chargeback criterion","criterion":"A chargeback shows on every statement it covers",`+
		`"move_to":["XY-4080","XY-4081"],"proposed_by":"qa"}`)
	open, err := f.st.OpenPersonDecisions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || !strings.Contains(got, fmt.Sprintf(`"decision":%d`, open[0].ID)) {
		t.Fatalf("result %s, open decisions %+v: want one decision, named in the result", got, open)
	}
	d := open[0]
	if d.Asker != decision.AskerTicketRequest || !slices.Equal(d.Tickets, []string{"XY-4073", "XY-4080", "XY-4081"}) ||
		!slices.Equal(d.Hold, []string{"XY-4073"}) || !strings.Contains(d.Question, "chargeback") || d.Recommended != decision.RequestApply {
		t.Errorf("decision = %+v", d)
	}
	architect := f.server(t, RoleArchitect, "architect", "")
	call(t, architect, "ticket_request", `{"summary":"Split part","blocks":["DEV-2"]}`)
	if open, _ := f.st.OpenPersonDecisions(context.Background()); len(open) != 1 {
		t.Errorf("open decisions = %+v, want the architect's split parts left to its own flow", open)
	}
}

func TestContracts(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")

	callFails(t, builder, "contract_get", `{"surface":"invoice-api"}`, "not found")
	if got := call(t, builder, "contract_propose", `{"surface":"invoice-api","text":"v1 text"}`); !strings.Contains(got, `"version":1`) {
		t.Errorf("contract_propose = %s, want version 1", got)
	}
	call(t, architect, "contract_freeze", `{"surface":"invoice-api","version":1}`)
	callFails(t, architect, "contract_freeze", `{"surface":"invoice-api","version":9}`, "not found")
	callFails(t, architect, "contract_freeze", `{"surface":"invoice-api"}`, "version")
	got := call(t, builder, "contract_get", `{"surface":"invoice-api"}`)
	if !strings.Contains(got, "v1 text") || !strings.Contains(got, `"author":"builder-DEV-1"`) {
		t.Errorf("contract_get = %s, want the frozen v1 by the builder", got)
	}
}

func TestContractRefuse(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	call(t, builder, "contract_propose", `{"surface":"invoice-api","text":"v1 text"}`)

	callFails(t, builder, "contract_refuse", `{"surface":"invoice-api","version":1,"reason":"mine"}`, "refused")
	callFails(t, architect, "contract_refuse", `{"surface":"invoice-api","version":1}`, "reason")
	callFails(t, architect, "contract_refuse", `{"surface":"invoice-api","version":9,"reason":"no"}`, "not found")
	if got := call(t, architect, "contract_refuse", `{"surface":"invoice-api","version":1,"reason":"no error cases"}`); !strings.Contains(got, `"refused":true`) {
		t.Errorf("contract_refuse = %s, want the version refused", got)
	}
	callFails(t, architect, "contract_freeze", `{"surface":"invoice-api","version":1}`, "refused")
	vs, err := f.st.ListContractVersions(context.Background(), f.run.ID, "invoice-api")
	if err != nil {
		t.Fatal(err)
	}
	if vs[0].RefusedReason != "no error cases" {
		t.Errorf("v1 = %+v, want refused with its reason", vs[0])
	}
}

func TestLeases(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	architect := f.server(t, RoleArchitect, "architect", "")
	db := f.server(t, RoleDB, "db", "")
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	other := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2")

	call(t, builder, "claim", `{"surface":"invoice-api","reason":"add a field"}`)
	call(t, builder, "claim", `{"surface":"migrations"}`)
	callFails(t, builder, "claim", `{"surface":"nowhere"}`, "claim")
	callFails(t, builder, "release", `{"surface":"invoice-api"}`, "no granted lease")

	// The DB agent grants migrations leases; the architect grants the rest.
	callFails(t, db, "grant", `{"request":1,"yes":true}`, "architect")
	callFails(t, architect, "grant", `{"request":2,"yes":true}`, "db")
	callFails(t, architect, "grant", `{"request":99,"yes":true}`, "not found")
	call(t, architect, "grant", `{"request":1,"yes":true,"reason":"go ahead"}`)
	call(t, db, "grant", `{"request":2,"yes":false,"reason":"wait for DEV-3"}`)

	callFails(t, other, "release", `{"surface":"invoice-api"}`, "no granted lease")
	call(t, builder, "release", `{"surface":"invoice-api"}`)

	leases, err := f.st.ListLeases(ctx, f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(leases) != 2 || leases[0].State != store.LeaseReleased || leases[1].State != store.LeaseRefused {
		t.Errorf("leases = %+v, want the first released and the second refused", leases)
	}
	if leases[0].TicketKey != "DEV-1" || leases[1].Reason != "wait for DEV-3" {
		t.Errorf("leases = %+v, want DEV-1's claim and the DB agent's reason", leases)
	}
}

func TestDBGrantGivesEachTicketItsOwnMigrationID(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.st.SaveSurface(ctx, store.Surface{RunID: f.run.ID, Name: "migrations", Paths: []string{"db/"}, Owner: RoleDB, Additive: true}); err != nil {
		t.Fatal(err)
	}
	db := f.server(t, RoleDB, "db", "")
	call(t, f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1"), "claim", `{"surface":"migrations"}`)
	call(t, f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2"), "claim", `{"surface":"migrations"}`)

	callFails(t, db, "grant", `{"request":1,"yes":true,"reason":"free"}`, "migration")
	if got := call(t, db, "grant", `{"request":1,"yes":true,"reason":"free","migration":"0007"}`); !strings.Contains(got, "0007") {
		t.Errorf("grant = %s, want it to name the migration id", got)
	}
	callFails(t, db, "grant", `{"request":2,"yes":true,"reason":"free","migration":"0007"}`, "DEV-1")
	call(t, db, "grant", `{"request":2,"yes":true,"reason":"free","migration":"0008"}`)

	ms, err := f.st.ListMigrations(ctx, f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 || ms[0].ID != "0007" || ms[0].TicketKey != "DEV-1" || ms[1].ID != "0008" || ms[1].TicketKey != "DEV-2" {
		t.Errorf("migrations = %+v, want 0007 for DEV-1 and 0008 for DEV-2", ms)
	}
}

func TestClaimNeedsATicket(t *testing.T) {
	f := newFixture(t)
	callFails(t, f.server(t, RoleDB, "db", ""), "claim", `{"surface":"migrations"}`, "ticket")
}

func TestDecide(t *testing.T) {
	f := newFixture(t)
	call(t, f.server(t, RoleArchitect, "architect", ""), "decide",
		`{"question":"Cents or units?","answer":"cents","reason":"no rounding","tickets":["DEV-1","DEV-2"]}`)
	ds, err := f.st.ListDecisions(context.Background(), f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].Answer != "cents" || !slices.Equal(ds[0].Tickets, []string{"DEV-1", "DEV-2"}) {
		t.Errorf("decisions = %+v", ds)
	}
}

func TestTasks(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	qa := f.server(t, RoleQA, "qa-1", "DEV-1")

	got := call(t, builder, "task_create", `{"title":"write contract"}`)
	if !strings.Contains(got, `"owner":"builder-DEV-1"`) || !strings.Contains(got, `"state":"open"`) || !strings.Contains(got, `"ticket":"DEV-1"`) {
		t.Errorf("task_create = %s, want it open, owned by the caller, on its ticket", got)
	}
	call(t, qa, "task_update", `{"id":1,"state":"done"}`)
	callFails(t, qa, "task_update", `{"id":7,"state":"done"}`, "not found")
	callFails(t, qa, "task_update", `{"id":1}`, "state")
	list := call(t, qa, "task_list", `{}`)
	if !strings.Contains(list, `"state":"done"`) || !strings.Contains(list, `"owner":"builder-DEV-1"`) {
		t.Errorf("task_list = %s, want the task done and still owned by the builder", list)
	}
}
