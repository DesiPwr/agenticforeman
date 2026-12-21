package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func (f *backendFixture) stackEvent(t *testing.T, key, kind string, body any) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: kind, Subject: key, Body: string(b)}); err != nil {
		t.Fatal(err)
	}
}

// stackHistory is a stack that came up, had its in-stack check fail then
// pass, and had one test run by QA.
func (f *backendFixture) stackHistory(t *testing.T, key string) {
	t.Helper()
	at := time.Unix(1795000000, 0).UTC()
	f.stackEvent(t, key, sandbox.EventStack, sandbox.StackStatus{Project: "afm2-dev-28", Health: sandbox.HealthHealthy})
	f.stackEvent(t, key, sandbox.EventStackCheck, sandbox.CheckRun{Name: "in-stack: go test ./...", Command: "go test ./...", By: "gate",
		Exit: 1, Output: "--- FAIL: TestLogin", At: at})
	f.stackEvent(t, key, sandbox.EventStackCheck, sandbox.CheckRun{Name: "test TestLogin", Command: "go test -run 'TestLogin' ./api", By: "qa",
		Passed: true, Output: "ok", At: at.Add(time.Minute)})
	f.stackEvent(t, key, sandbox.EventStackCheck, sandbox.CheckRun{Name: "in-stack: go test ./...", Command: "go test ./...", By: "gate",
		Passed: true, Output: "ok ./...", At: at.Add(2 * time.Minute)})
}

func TestBackendTicketShowsItsStack(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28"); err != nil || tk.Stack != nil {
		t.Fatalf("Ticket = %+v, %v; want no stack before any stack event", tk, err)
	}
	f.stackHistory(t, "DEV-28")
	appendSample(t, f.st, resources.Sample{RunID: f.run.ID, At: time.Unix(100, 0).UTC(), Tickets: []resources.TicketUsage{
		{Ticket: "DEV-28", Project: "afm2-dev-28", Stack: resources.Usage{MemoryBytes: 600 << 20}},
	}})

	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	s := tk.Stack
	if s == nil || s.Project != "afm2-dev-28" || s.Health != sandbox.HealthHealthy || s.MemoryBytes != 600<<20 {
		t.Fatalf("stack = %+v, want healthy with its memory", s)
	}
	// The latest of each check, in the order each was first run.
	if len(s.Checks) != 2 || s.Checks[0].Name != "in-stack: go test ./..." || !s.Checks[0].Passed || s.Checks[0].Output != "ok ./..." ||
		s.Checks[1].By != "qa" || !s.Checks[1].Passed {
		t.Errorf("checks = %+v, want the latest of each", s.Checks)
	}
}

func TestBackendResourcesShowEachStacksHealthAndChecks(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	f.stackHistory(t, "DEV-28")
	f.stackEvent(t, "DEV-29", sandbox.EventStack, sandbox.StackStatus{Project: "afm2-dev-29", Health: sandbox.HealthFailed, Reason: "db is unhealthy"})
	appendSample(t, f.st, resources.Sample{RunID: f.run.ID, At: time.Unix(100, 0).UTC(), Tickets: []resources.TicketUsage{
		ticketAt("DEV-28", 50, 900<<20), ticketAt("DEV-29", 10, 100<<20), ticketAt("DEV-30", 1, 1),
	}})
	got, err := f.b.Resources(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]resources.TicketUsage{}
	for _, tu := range got.Tickets {
		by[tu.Ticket] = tu
	}
	if a := by["DEV-28"]; a.StackHealth != sandbox.HealthHealthy || len(a.StackChecks) != 2 || !a.StackChecks[0].Passed {
		t.Errorf("DEV-28 = %+v, want healthy with its checks", a)
	}
	if b := by["DEV-29"]; b.StackHealth != sandbox.HealthFailed || b.StackReason != "db is unhealthy" {
		t.Errorf("DEV-29 = %+v, want its failed stack with why", b)
	}
	if c := by["DEV-30"]; c.StackHealth != "" || c.StackChecks != nil {
		t.Errorf("DEV-30 = %+v, want no stack", c)
	}
}
