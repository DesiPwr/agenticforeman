package resources

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

type fakeProcs struct {
	rows []Process
	err  error
}

func (f fakeProcs) Processes(context.Context) ([]Process, error) { return f.rows, f.err }

type fakeStacks struct {
	use  map[string]Usage
	err  error
	asks *[]string
}

func (f fakeStacks) Stacks(_ context.Context, projects []string) (map[string]Usage, error) {
	if f.asks != nil {
		*f.asks = append(*f.asks, projects...)
	}
	return f.use, f.err
}

type fakeEvents struct {
	kinds, subjects, bodies []string
	err                     error
}

func (f *fakeEvents) AppendSample(_ context.Context, _ int64, kind, subject, body string) error {
	f.kinds, f.subjects, f.bodies = append(f.kinds, kind), append(f.subjects, subject), append(f.bodies, body)
	return f.err
}

var at = time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)

func newTestSampler(t *testing.T, cfg Config) *Sampler {
	t.Helper()
	cfg.RunID = 7
	cfg.Now = func() time.Time { return at }
	cfg.CPUs = 8
	cfg.MemoryTotal = func(context.Context) int64 { return 16 << 30 }
	s, err := NewSampler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSampleGroupsAgentsAndStacksByTicketHeaviestFirst(t *testing.T) {
	var asked []string
	ev := &fakeEvents{}
	s := newTestSampler(t, Config{
		Procs: fakeProcs{rows: []Process{
			{PGID: 100, Usage: Usage{CPUPercent: 50, MemoryBytes: 100 << 20}},
			{PGID: 100, Usage: Usage{CPUPercent: 25, MemoryBytes: 50 << 20}},
			{PGID: 200, Usage: Usage{CPUPercent: 10, MemoryBytes: 300 << 20}},
			{PGID: 300, Usage: Usage{CPUPercent: 5, MemoryBytes: 10 << 20}},
			{PGID: 1, Usage: Usage{CPUPercent: 1, MemoryBytes: 1 << 20}},
		}},
		Stacks: fakeStacks{asks: &asked, use: map[string]Usage{"afm7-dev-2": {CPUPercent: 40, MemoryBytes: 1 << 30}}},
		Agents: func() []Group {
			return []Group{
				{Agent: "builder-DEV-1", Role: "builder", Ticket: "DEV-1", PGID: 100},
				{Role: "reviewer", Ticket: "DEV-1", PGID: 200},
				{Agent: "architect", Role: "architect", PGID: 300},
				{Agent: "builder-DEV-3", Role: "builder", Ticket: "DEV-3", PGID: 999}, // gone before ps ran
			}
		},
		Projects: func(context.Context) (map[string]string, error) {
			return map[string]string{"DEV-1": "afm7-dev-1", "DEV-2": "afm7-dev-2", "DEV-3": "afm7-dev-3"}, nil
		},
		Events: ev,
	})
	got, err := s.Sample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 3 {
		t.Errorf("stacks asked about %v, want the three tickets' projects", asked)
	}
	wantMachine := Machine{CPUs: 8, MemoryTotalBytes: 16 << 30, Usage: Usage{CPUPercent: 91, MemoryBytes: 461 << 20}}
	if got.Machine != wantMachine || got.RunID != 7 || !got.At.Equal(at) {
		t.Errorf("machine %+v run %d at %v, want %+v run 7 at %v", got.Machine, got.RunID, got.At, wantMachine, at)
	}
	// DEV-2's stack is the heaviest; DEV-1 is its two agents; DEV-3's agent
	// had exited, so it does not appear.
	wantTickets := []TicketUsage{
		{Ticket: "DEV-2", Project: "afm7-dev-2", Stack: Usage{CPUPercent: 40, MemoryBytes: 1 << 30}, Usage: Usage{CPUPercent: 40, MemoryBytes: 1 << 30}},
		{Ticket: "DEV-1", Project: "afm7-dev-1", Agents: Usage{CPUPercent: 85, MemoryBytes: 450 << 20}, Usage: Usage{CPUPercent: 85, MemoryBytes: 450 << 20}},
	}
	if !equalTickets(got.Tickets, wantTickets) {
		t.Errorf("tickets\n got %+v\nwant %+v", got.Tickets, wantTickets)
	}
	wantAgents := []string{"reviewer", "builder-DEV-1", "architect"}
	if len(got.Agents) != len(wantAgents) {
		t.Fatalf("agents %+v, want %v", got.Agents, wantAgents)
	}
	for i, a := range got.Agents {
		if a.Agent != wantAgents[i] {
			t.Errorf("agent %d is %s, want %s (heaviest first)", i, a.Agent, wantAgents[i])
		}
	}
	if len(ev.kinds) != 1 || ev.kinds[0] != EventSampled || ev.subjects[0] != "run" {
		t.Fatalf("events %v %v, want one %s on run", ev.kinds, ev.subjects, EventSampled)
	}
	var back Sample
	if err := json.Unmarshal([]byte(ev.bodies[0]), &back); err != nil || !equalTickets(back.Tickets, wantTickets) {
		t.Errorf("event body %s does not read back as the sample: %v", ev.bodies[0], err)
	}
}

func equalTickets(a, b []TicketUsage) bool {
	return reflect.DeepEqual(a, b)
}

func TestSampleKeepsAgentsWhenStacksFail(t *testing.T) {
	ev := &fakeEvents{}
	s := newTestSampler(t, Config{
		Procs:    fakeProcs{rows: []Process{{PGID: 100, Usage: Usage{MemoryBytes: 1}}}},
		Stacks:   fakeStacks{err: errors.New("docker is not running")},
		Agents:   func() []Group { return []Group{{Agent: "builder-DEV-1", Ticket: "DEV-1", PGID: 100}} },
		Projects: func(context.Context) (map[string]string, error) { return map[string]string{"DEV-1": "p"}, nil },
		Events:   ev,
	})
	got, err := s.Sample(context.Background())
	if err == nil {
		t.Error("a failed stack read was not reported")
	}
	if len(got.Tickets) != 1 || len(got.Agents) != 1 || len(ev.kinds) != 1 {
		t.Errorf("sample %+v, events %v: want the agent kept and the sample recorded", got, ev.kinds)
	}
}

func TestSampleFailsWhenProcessesCannotBeRead(t *testing.T) {
	ev := &fakeEvents{}
	s := newTestSampler(t, Config{Procs: fakeProcs{err: errors.New("no ps")}, Events: ev})
	if _, err := s.Sample(context.Background()); err == nil || len(ev.kinds) != 0 {
		t.Errorf("err %v, events %v: want an error and nothing recorded", err, ev.kinds)
	}
}

func TestNewSamplerNeedsItsParts(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no run":       {Procs: fakeProcs{}, Events: &fakeEvents{}},
		"no processes": {RunID: 1, Events: &fakeEvents{}},
		"no events":    {RunID: 1, Procs: fakeProcs{}},
	} {
		if _, err := NewSampler(cfg); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestRunSamplesAtOnceThenEveryInterval(t *testing.T) {
	ev := &fakeEvents{}
	s := newTestSampler(t, Config{Procs: fakeProcs{}, Events: ev, Interval: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	deadline := time.After(5 * time.Second)
	for {
		s.mu.Lock()
		n := s.taken
		s.mu.Unlock()
		if n >= 3 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("only %d samples in 5s", n)
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	<-done
}

func TestSummarisePeaksAndAverages(t *testing.T) {
	samples := []Sample{
		{Tickets: []TicketUsage{
			{Ticket: "DEV-1", Usage: Usage{CPUPercent: 30, MemoryBytes: 300}},
			{Ticket: "DEV-2", Usage: Usage{CPUPercent: 90, MemoryBytes: 50}},
		}},
		// The peak came first, so a later, lower reading must not replace it.
		{Tickets: []TicketUsage{{Ticket: "DEV-1", Usage: Usage{CPUPercent: 10, MemoryBytes: 100}}}},
		{},
	}
	got := Summarise(5, samples)
	want := RunResources{RunID: 5, Samples: 3, Tickets: []TicketPeak{
		{Ticket: "DEV-1", Samples: 2, PeakCPU: 30, AvgCPU: 20, PeakMemory: 300, AvgMemory: 200},
		{Ticket: "DEV-2", Samples: 1, PeakCPU: 90, AvgCPU: 90, PeakMemory: 50, AvgMemory: 50},
	}}
	if got.RunID != want.RunID || got.Samples != want.Samples || len(got.Tickets) != len(want.Tickets) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want.Tickets {
		if got.Tickets[i] != want.Tickets[i] {
			t.Errorf("ticket %d: got %+v, want %+v", i, got.Tickets[i], want.Tickets[i])
		}
	}
	if empty := Summarise(5, nil); empty.Samples != 0 || empty.Tickets == nil {
		t.Errorf("no samples: %+v, want zero samples and an empty (not null) list", empty)
	}
}

func TestSortBreaksTiesByName(t *testing.T) {
	ts := []TicketUsage{{Ticket: "DEV-2"}, {Ticket: "DEV-1"}}
	sortTickets(ts)
	if ts[0].Ticket != "DEV-1" {
		t.Errorf("order %v, want DEV-1 first on a tie", ts)
	}
	as := []AgentUsage{{Agent: "b"}, {Agent: "a"}}
	sortAgents(as)
	if as[0].Agent != "a" {
		t.Errorf("order %v, want a first on a tie", as)
	}
}

// Each sample carries plan usage once a turn has reported it, so a run's
// report can say what the plan stood at when it started and ended.
func TestSampleRecordsPlanUsageOnceReported(t *testing.T) {
	for _, tt := range []struct {
		name            string
		current, weekly float64
		want            *PlanUsage
	}{
		{"reported", 0.4, 0.7, &PlanUsage{Current: 0.4, Weekly: 0.7, Windows: []PlanWindow{}}},
		{"not yet reported", 0, 0, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ev := &fakeEvents{}
			s := newTestSampler(t, Config{
				Procs: fakeProcs{}, Events: ev,
				Plan: func() (float64, float64) { return tt.current, tt.weekly },
			})
			got, err := s.Sample(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			var back Sample
			if err := json.Unmarshal([]byte(ev.bodies[0]), &back); err != nil {
				t.Fatal(err)
			}
			if !samePlan(got.Plan, tt.want) || !samePlan(back.Plan, tt.want) {
				t.Errorf("plan usage %+v, recorded %+v, want %+v", got.Plan, back.Plan, tt.want)
			}
		})
	}
}

func samePlan(a, b *PlanUsage) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Current == b.Current && a.Weekly == b.Weekly && sameWindows(a.Windows, b.Windows)
}
