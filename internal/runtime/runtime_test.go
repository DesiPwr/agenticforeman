package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeRuntime is a runtime with the capabilities it is given. Each turn runs
// the next scripted func, which plays the agent: it can emit events, use the
// hub, or do nothing.
type fakeRuntime struct {
	caps   []Capability
	tokens Tokens // what every turn reports it used
	fail   error  // what every turn returns, with its result

	mu      sync.Mutex
	turns   []func(req Request)
	starts  []Request
	resumes []Request
}

func (f *fakeRuntime) Name() string               { return "fake" }
func (f *fakeRuntime) Capabilities() []Capability { return f.caps }

func (f *fakeRuntime) Start(_ context.Context, req Request) (Result, error) {
	f.mu.Lock()
	f.starts = append(f.starts, req)
	f.mu.Unlock()
	return f.turn(req), f.fail
}

func (f *fakeRuntime) Resume(_ context.Context, req Request) (Result, error) {
	f.mu.Lock()
	f.resumes = append(f.resumes, req)
	f.mu.Unlock()
	return f.turn(req), f.fail
}

func (f *fakeRuntime) turn(req Request) Result {
	f.mu.Lock()
	var next func(Request)
	if len(f.turns) > 0 {
		next, f.turns = f.turns[0], f.turns[1:]
	}
	f.mu.Unlock()
	if next != nil {
		next(req)
	}
	return Result{SessionID: "sess-1", Text: "done", Tokens: f.tokens}
}

type fixture struct {
	st  *store.Store
	run store.Run
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	return fixture{st: st, run: run}
}

// send sends the builder a message from the architect.
func (f fixture) send(t *testing.T, kind, body string) store.Message {
	t.Helper()
	m, err := f.st.SendMessage(context.Background(), store.Message{RunID: f.run.ID, From: "architect", To: builder.Name, Kind: kind, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (f fixture) kinds(t *testing.T) []string {
	t.Helper()
	ev, err := f.st.ListEvents(context.Background(), f.run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(ev))
	for i, e := range ev {
		out[i] = e.Kind
	}
	return out
}

func (f fixture) driver(t *testing.T, rt Runtime, needs ...Capability) *Driver {
	t.Helper()
	d, err := NewDriver(rt, f.st, DriverConfig{RunID: f.run.ID, Needs: needs, Procs: fixedProcs(true)})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	return d
}

var builder = Agent{Role: "builder", Name: "builder-DEV-1", Ticket: "DEV-1"}

func TestPlanUsesTheDocumentedFallbacks(t *testing.T) {
	need := []Capability{Resume, HubTools, EditGuard, MidTurnMessages, StopGuard}
	cases := []struct {
		name      string
		have      []Capability
		fallbacks map[Capability]Fallback
		refused   Capability
	}{
		{name: "every capability", have: All(), fallbacks: map[Capability]Fallback{}},
		{name: "no hooks", have: []Capability{Resume, StreamEvents, HubTools}, fallbacks: map[Capability]Fallback{
			EditGuard: PushCheck, MidTurnMessages: NextPrompt, StopGuard: ResumeWithReminder,
		}},
		{name: "no hub tools", have: []Capability{Resume, EditGuard, MidTurnMessages, StopGuard}, refused: HubTools},
		{name: "no resume", have: []Capability{HubTools, EditGuard, MidTurnMessages, StopGuard}, refused: Resume},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := NewPlan(c.have, need)
			if c.refused != "" {
				if err == nil || !strings.Contains(err.Error(), string(c.refused)) {
					t.Fatalf("NewPlan = %v, want a refusal naming %s", err, c.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewPlan: %v", err)
			}
			checkFallbacks(t, p, need, c.fallbacks)
		})
	}
}

// checkFallbacks fails t unless p uses exactly the fallbacks in want.
func checkFallbacks(t *testing.T, p Plan, need []Capability, want map[Capability]Fallback) {
	t.Helper()
	for _, c := range need {
		if got := p.Fallback(c); got != want[c] {
			t.Errorf("fallback for %s = %q, want %q", c, got, want[c])
		}
	}
}

func TestDriverRefusesARuntimeMissingACapabilityWithNoFallback(t *testing.T) {
	f := newFixture(t)
	_, err := NewDriver(&fakeRuntime{caps: []Capability{Resume}}, f.st, DriverConfig{RunID: f.run.ID, Needs: []Capability{HubTools}})
	if err == nil || !strings.Contains(err.Error(), "fake") {
		t.Errorf("NewDriver = %v, want a refusal naming the runtime", err)
	}
	if _, err := NewDriver(&fakeRuntime{caps: All()}, f.st, DriverConfig{}); err == nil {
		t.Error("NewDriver without a run succeeded, want an error")
	}
}

func TestDriverWritesTheAgentsEventsToTheHub(t *testing.T) {
	f := newFixture(t)
	rt := &fakeRuntime{caps: All(), turns: []func(Request){func(req Request) {
		req.OnEvent(Event{Kind: EventSession, SessionID: "sess-1"})
		req.OnEvent(Event{Kind: EventToolUse, Tool: "Edit", Input: []byte(`{"file_path":"a.go"}`)})
		req.OnEvent(Event{Kind: EventTurnEnd, Text: "done"})
	}}}
	d := f.driver(t, rt, HubTools)

	if _, err := d.Start(context.Background(), Request{Agent: builder, Prompt: "build it"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	want := []string{"agent_session", "agent_tool_use", "agent_turn_end"}
	if got := f.kinds(t); !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	ev, _ := f.st.ListEvents(context.Background(), f.run.ID, 0)
	if ev[1].Subject != "builder-DEV-1" || !strings.Contains(ev[1].Body, `"tool":"Edit"`) || !strings.Contains(ev[1].Body, `"ticket":"DEV-1"`) {
		t.Errorf("tool event = %+v, want it to name the agent, ticket and tool", ev[1])
	}
	if rt.starts[0].Prompt != "build it" {
		t.Errorf("prompt = %q, want it unchanged when the runtime delivers mid-turn", rt.starts[0].Prompt)
	}
}

func TestDriverPutsMessagesInTheNextPromptWithoutMidTurnDelivery(t *testing.T) {
	f := newFixture(t)
	rt := &fakeRuntime{caps: []Capability{Resume, StreamEvents, HubTools, EditGuard, StopGuard}}
	d := f.driver(t, rt, HubTools, MidTurnMessages)
	f.send(t, store.KindInfo, "the API moved to v2")

	if _, err := d.Start(context.Background(), Request{Agent: builder, Prompt: "build it"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Resume(context.Background(), Request{Agent: builder, SessionID: "sess-1", Prompt: "carry on"}); err != nil {
		t.Fatal(err)
	}
	first := rt.starts[0].Prompt
	if !strings.Contains(first, "the API moved to v2") || !strings.HasSuffix(first, "build it") {
		t.Errorf("first prompt = %q, want the message, then the prompt", first)
	}
	if again := rt.resumes[0].Prompt; again != "carry on" {
		t.Errorf("second prompt = %q, want no message delivered twice", again)
	}
	if !slices.Contains(f.kinds(t), hub.EventDelivered) {
		t.Errorf("events = %v, want the delivery logged", f.kinds(t))
	}
}

func TestDriverResumesWithAReminderWithoutAStopGuard(t *testing.T) {
	f := newFixture(t)
	m := f.send(t, store.KindBlocking, "rename the field")
	acks := func(Request) {
		if err := f.st.MarkRead(context.Background(), f.run.ID, m.ID); err != nil {
			t.Error(err)
		}
	}
	idle := func(Request) {}
	rt := &fakeRuntime{caps: []Capability{Resume, StreamEvents, HubTools, EditGuard, MidTurnMessages}, turns: []func(Request){idle, idle, acks}}
	d := f.driver(t, rt, HubTools, StopGuard)

	if _, err := d.Start(context.Background(), Request{Agent: builder, Prompt: "build it"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(rt.resumes) != 2 {
		t.Fatalf("%d reminders, want 2: the agent acted on the second", len(rt.resumes))
	}
	r := rt.resumes[0]
	if r.SessionID != "sess-1" || r.Agent != builder || !strings.Contains(r.Prompt, "rename the field") || !strings.Contains(r.Prompt, "ack") {
		t.Errorf("reminder = %+v, want the session resumed with the message and how to ack it", r)
	}
}

func TestDriverStallsAnAgentThatIgnoresReminders(t *testing.T) {
	f := newFixture(t)
	f.send(t, store.KindBlocking, "rename the field")
	rt := &fakeRuntime{caps: []Capability{Resume, StreamEvents, HubTools, EditGuard, MidTurnMessages}}
	d := f.driver(t, rt, HubTools, StopGuard)

	_, err := d.Start(context.Background(), Request{Agent: builder, Prompt: "build it"})
	if !errors.Is(err, ErrBlockingUnhandled) || !strings.Contains(err.Error(), "rename the field") {
		t.Fatalf("Start = %v, want ErrBlockingUnhandled with the message", err)
	}
	if len(rt.resumes) != hub.MaxStopBlocks {
		t.Errorf("%d reminders, want %d", len(rt.resumes), hub.MaxStopBlocks)
	}
}

// With a native Stop guard the hook gives up inside the turn; the driver
// reads that from the hub and stalls the ticket with the message.
func TestDriverStallsWhenTheStopHookGaveUp(t *testing.T) {
	f := newFixture(t)
	f.send(t, store.KindBlocking, "rename the field")
	stopsUntilGivenUp := func(Request) {
		s, err := hub.New(f.st, hub.Identity{RunID: f.run.ID, Role: builder.Role, Agent: builder.Name, Ticket: builder.Ticket})
		if err != nil {
			t.Fatal(err)
		}
		for range hub.MaxStopBlocks + 1 {
			var out strings.Builder
			if err := s.Hook(context.Background(), hub.HookStop, "", strings.NewReader(`{}`), &out); err != nil {
				t.Fatal(err)
			}
		}
	}
	rt := &fakeRuntime{caps: All(), turns: []func(Request){stopsUntilGivenUp}}
	d := f.driver(t, rt, HubTools, StopGuard)

	_, err := d.Start(context.Background(), Request{Agent: builder, Prompt: "build it"})
	if !errors.Is(err, ErrBlockingUnhandled) || !strings.Contains(err.Error(), "rename the field") {
		t.Fatalf("Start = %v, want ErrBlockingUnhandled with the message", err)
	}
	if len(rt.resumes) != 0 {
		t.Errorf("%d resumes, want none: the hook already held the agent", len(rt.resumes))
	}
}

// A Stop hook that failed (it fails open) leaves the message open with no
// giving up recorded; the driver's own check still catches it.
func TestDriverBacksUpAStopHookThatFailed(t *testing.T) {
	f := newFixture(t)
	m := f.send(t, store.KindBlocking, "rename the field")
	acks := func(Request) {
		if err := f.st.MarkRead(context.Background(), f.run.ID, m.ID); err != nil {
			t.Error(err)
		}
	}
	rt := &fakeRuntime{caps: All(), turns: []func(Request){func(Request) {}, acks}}
	d := f.driver(t, rt, HubTools, StopGuard)
	if _, err := d.Start(context.Background(), Request{Agent: builder, Prompt: "build it"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(rt.resumes) != 1 {
		t.Errorf("%d reminders, want 1", len(rt.resumes))
	}
}

func TestDriverPassesAnAgentWithoutAHubStraightThrough(t *testing.T) {
	f := newFixture(t)
	rt := &fakeRuntime{caps: All()}
	d := f.driver(t, rt, HubTools)
	if _, err := d.Start(context.Background(), Request{Prompt: "review it"}); err != nil {
		t.Fatal(err)
	}
	if got := f.kinds(t); len(got) != 0 {
		t.Errorf("events = %v, want none for an agent with no hub identity", got)
	}
}

// A Stop hook that failed open on the first turn, then held the agent until
// it gave up during the reminder: the driver must stop reminding there, or the
// agent is held far more than MaxStopBlocks times in a row.
func TestRemindStopsWhenTheStopHookGivesUp(t *testing.T) {
	f := newFixture(t)
	f.send(t, store.KindBlocking, "rename the field")
	givesUp := func(Request) {
		s, err := hub.New(f.st, hub.Identity{RunID: f.run.ID, Role: builder.Role, Agent: builder.Name, Ticket: builder.Ticket})
		if err != nil {
			t.Fatal(err)
		}
		for range hub.MaxStopBlocks + 1 {
			var out strings.Builder
			if err := s.Hook(context.Background(), hub.HookStop, "", strings.NewReader(`{}`), &out); err != nil {
				t.Fatal(err)
			}
		}
	}
	failedOpen := func(Request) {}
	rt := &fakeRuntime{caps: All(), turns: []func(Request){failedOpen, givesUp, givesUp, givesUp}}
	d := f.driver(t, rt, HubTools, StopGuard)

	_, err := d.Start(context.Background(), Request{Agent: builder, Prompt: "build it"})
	if !errors.Is(err, ErrBlockingUnhandled) {
		t.Fatalf("Start = %v, want ErrBlockingUnhandled", err)
	}
	if len(rt.resumes) != 1 {
		t.Errorf("%d reminder resumes, want 1: the hook gave up during the first", len(rt.resumes))
	}
}

func (f fixture) usage(t *testing.T) []store.UsageTotal {
	t.Helper()
	got, err := f.st.UsageTotals(context.Background(), f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Every turn the driver runs is recorded, reminders included, by the
// agent's role and ticket.
func TestDriverRecordsEachTurnsTokens(t *testing.T) {
	f := newFixture(t)
	m := f.send(t, store.KindBlocking, "rename the field")
	acks := func(Request) {
		if err := f.st.MarkRead(context.Background(), f.run.ID, m.ID); err != nil {
			t.Error(err)
		}
	}
	used := Tokens{Input: 1, CacheWrite: 2, CacheRead: 3, Output: 4, CostUSD: 0.5}
	rt := &fakeRuntime{caps: All(), tokens: used, turns: []func(Request){func(Request) {}, acks}}
	d := f.driver(t, rt, HubTools, StopGuard)
	if _, err := d.Start(context.Background(), Request{Agent: builder, Prompt: "build it"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	want := []store.UsageTotal{{Ticket: "DEV-1", Role: "builder", Turns: 2, Tokens: used.Add(used)}}
	if got := f.usage(t); !slices.Equal(got, want) {
		t.Errorf("usage = %+v, want %+v", got, want)
	}
}

// An agent with a role but no hub name, such as QA, has no hub but its turns
// still count; a failed turn was still paid for.
func TestDriverRecordsTurnsWithoutAHubAndFailedTurns(t *testing.T) {
	f := newFixture(t)
	used := Tokens{Input: 5, CostUSD: 0.25}
	rt := &fakeRuntime{caps: All(), tokens: used, fail: errors.New("agent failed")}
	d := f.driver(t, rt, HubTools)
	qa := Agent{Role: hub.RoleQA, Ticket: "DEV-1"}
	if _, err := d.Start(context.Background(), Request{Agent: qa, Prompt: "check it"}); err == nil {
		t.Fatal("Start: no error")
	}
	if got := f.kinds(t); len(got) != 0 {
		t.Errorf("events = %v, want none for an agent with no hub name", got)
	}
	if got := rt.starts[0].Agent; got != (Agent{}) {
		t.Errorf("runtime saw agent %+v, want none, so it gives the turn no hub", got)
	}
	// The owner still says whose turn it is, so resource readings can name it.
	if got := rt.starts[0].Owner; got != qa {
		t.Errorf("runtime saw owner %+v, want %+v", got, qa)
	}
	want := []store.UsageTotal{{Ticket: "DEV-1", Role: "qa", Turns: 1, Tokens: used}}
	if got := f.usage(t); !slices.Equal(got, want) {
		t.Errorf("usage = %+v, want %+v", got, want)
	}
}

// A runtime that reports no use records nothing, rather than empty turns.
func TestDriverSkipsTurnsThatReportNoUse(t *testing.T) {
	f := newFixture(t)
	d := f.driver(t, &fakeRuntime{caps: All()}, HubTools)
	if _, err := d.Start(context.Background(), Request{Agent: builder, Prompt: "build it"}); err != nil {
		t.Fatal(err)
	}
	if got := f.usage(t); len(got) != 0 {
		t.Errorf("usage = %+v, want none", got)
	}
}

// A runner used without a driver, as the planner's architect is, still has
// its turns recorded.
func TestMeteredRecordsTurnsOutsideADriver(t *testing.T) {
	f := newFixture(t)
	used := Tokens{Output: 9, CostUSD: 0.75}
	rt := &fakeRuntime{caps: All(), tokens: used}
	m := NewMetered(rt, f.st, f.run.ID, nil)
	architect := Agent{Role: hub.RoleArchitect}
	if _, err := m.Start(context.Background(), Request{Agent: architect, Prompt: "plan it"}); err != nil {
		t.Fatal(err)
	}
	want := []store.UsageTotal{{Role: "architect", Turns: 1, Tokens: used}}
	if got := f.usage(t); !slices.Equal(got, want) {
		t.Errorf("usage = %+v, want %+v", got, want)
	}
	if rt.starts[0].Agent != architect {
		t.Errorf("runtime saw agent %+v, want the request's", rt.starts[0].Agent)
	}
}
