package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestMessages(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)

	sent, err := s.SendMessage(ctx, Message{RunID: run.ID, From: "architect", To: "builder-DEV-1", Kind: KindBlocking, Body: "use v2"})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if sent.ID == 0 || !sent.CreatedAt.Equal(fixedNow) || !sent.ReadAt.IsZero() {
		t.Errorf("SendMessage = %+v, want an id, the send time and unread", sent)
	}
	if _, err := s.SendMessage(ctx, Message{RunID: run.ID, From: "architect", To: "builder-DEV-2", Kind: KindInfo, Body: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendMessage(ctx, Message{RunID: run.ID, From: "a", To: "b", Kind: "shout", Body: "x"}); err == nil {
		t.Error("SendMessage with an unknown kind succeeded, want an error")
	}

	inbox, err := s.Inbox(ctx, run.ID, "builder-DEV-1")
	if err != nil {
		t.Fatalf("Inbox: %v", err)
	}
	if len(inbox) != 1 || inbox[0] != sent {
		t.Fatalf("Inbox = %+v, want only %+v", inbox, sent)
	}
	if err := s.MarkRead(ctx, run.ID, sent.ID); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	if inbox, _ = s.Inbox(ctx, run.ID, "builder-DEV-1"); len(inbox) != 0 {
		t.Errorf("Inbox after MarkRead = %+v, want empty", inbox)
	}
	all, err := s.ListMessages(ctx, run.ID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(all) != 2 || !all[0].ReadAt.Equal(fixedNow) {
		t.Errorf("ListMessages = %+v, want two with the first read", all)
	}
}

func TestTasks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)

	task, err := s.CreateTask(ctx, Task{RunID: run.ID, TicketKey: "DEV-1", Title: "write contract", Owner: "builder-DEV-1", State: "open"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if err := s.UpdateTask(ctx, run.ID, task.ID, "done", "architect"); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	list, err := s.ListTasks(ctx, run.ID)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	task.State, task.Owner = "done", "architect"
	if len(list) != 1 || list[0] != task {
		t.Errorf("ListTasks = %+v, want %+v", list, task)
	}
}

func TestSurfacesAndLeases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)

	surf := Surface{RunID: run.ID, Name: "billing.api", Paths: []string{"api/**", "types.go"}, Contract: "docs/api.md", Owner: "architect", Additive: true}
	if err := s.SaveSurface(ctx, surf); err != nil {
		t.Fatalf("SaveSurface: %v", err)
	}
	surfaces, err := s.ListSurfaces(ctx, run.ID)
	if err != nil {
		t.Fatalf("ListSurfaces: %v", err)
	}
	if len(surfaces) != 1 || !surfacesEqual(surfaces[0], surf) {
		t.Errorf("ListSurfaces = %+v, want %+v", surfaces, surf)
	}

	if _, err := s.RequestLease(ctx, Lease{RunID: run.ID, Surface: "no.such", TicketKey: "DEV-1"}); err == nil {
		t.Error("RequestLease on an unknown surface succeeded, want an error")
	}
	lease, err := s.RequestLease(ctx, Lease{RunID: run.ID, Surface: "billing.api", TicketKey: "DEV-1"})
	if err != nil {
		t.Fatalf("RequestLease: %v", err)
	}
	if lease.State != LeaseRequested {
		t.Errorf("new lease state = %q, want %q", lease.State, LeaseRequested)
	}
	if err := s.SetLeaseState(ctx, run.ID, lease.ID, LeaseGranted, "producer"); err != nil {
		t.Fatalf("SetLeaseState: %v", err)
	}
	if err := s.SetLeaseState(ctx, run.ID, lease.ID, "stolen", ""); err == nil {
		t.Error("SetLeaseState to an unknown state succeeded, want an error")
	}
	leases, err := s.ListLeases(ctx, run.ID)
	if err != nil {
		t.Fatalf("ListLeases: %v", err)
	}
	lease.State, lease.Reason = LeaseGranted, "producer"
	if len(leases) != 1 || leases[0] != lease {
		t.Errorf("ListLeases = %+v, want %+v", leases, lease)
	}
}

func TestContractVersions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	if err := s.SaveSurface(ctx, Surface{RunID: run.ID, Name: "billing.api"}); err != nil {
		t.Fatal(err)
	}

	if _, err := s.FrozenContract(ctx, run.ID, "billing.api"); !errors.Is(err, ErrNotFound) {
		t.Errorf("FrozenContract before any version: err = %v, want ErrNotFound", err)
	}
	v1, err := s.ProposeContract(ctx, run.ID, "billing.api", "builder-DEV-1", "v1 text")
	if err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}
	v2, err := s.ProposeContract(ctx, run.ID, "billing.api", "builder-DEV-1", "v2 text")
	if err != nil {
		t.Fatalf("ProposeContract again: %v", err)
	}
	if v1.Version != 1 || v2.Version != 2 {
		t.Errorf("versions = %d, %d; want 1, 2", v1.Version, v2.Version)
	}
	if _, err := s.ProposeContract(ctx, run.ID, "no.such", "b", "x"); err == nil {
		t.Error("ProposeContract on an unknown surface succeeded, want an error")
	}
	checkFreeze(t, s, run.ID)
}

// checkFreeze freezes v1 then v2 of billing.api and checks consumers read v2.
func checkFreeze(t *testing.T, s *Store, runID int64) {
	t.Helper()
	ctx := context.Background()
	if err := s.FreezeContract(ctx, runID, "billing.api", 1); err != nil {
		t.Fatalf("FreezeContract 1: %v", err)
	}
	if err := s.FreezeContract(ctx, runID, "billing.api", 2); err != nil {
		t.Fatalf("FreezeContract 2: %v", err)
	}
	if err := s.FreezeContract(ctx, runID, "billing.api", 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("FreezeContract of a missing version: err = %v, want ErrNotFound", err)
	}
	frozen, err := s.FrozenContract(ctx, runID, "billing.api")
	if err != nil {
		t.Fatalf("FrozenContract: %v", err)
	}
	if frozen.Version != 2 || frozen.Body != "v2 text" || !frozen.FrozenAt.Equal(fixedNow) {
		t.Errorf("FrozenContract = %+v, want version 2 frozen", frozen)
	}
	versions, err := s.ListContractVersions(ctx, runID, "billing.api")
	if err != nil {
		t.Fatalf("ListContractVersions: %v", err)
	}
	if len(versions) != 2 || versions[0].Body != "v1 text" {
		t.Errorf("ListContractVersions = %+v, want v1 then v2", versions)
	}
}

func TestDecisionsAndEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)

	d, err := s.RecordDecision(ctx, Decision{RunID: run.ID, Question: "one table?", Answer: "yes", Reason: "simpler", Tickets: []string{"DEV-1", "DEV-2"}})
	if err != nil {
		t.Fatalf("RecordDecision: %v", err)
	}
	decisions, err := s.ListDecisions(ctx, run.ID)
	if err != nil {
		t.Fatalf("ListDecisions: %v", err)
	}
	if len(decisions) != 1 || decisions[0].ID != d.ID || !slices.Equal(decisions[0].Tickets, d.Tickets) {
		t.Errorf("ListDecisions = %+v, want %+v", decisions, d)
	}

	first, err := s.AppendEvent(ctx, Event{RunID: run.ID, Kind: "ticket.state", Subject: "DEV-1", Body: "building"})
	if err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	second, err := s.AppendEvent(ctx, Event{RunID: run.ID, Kind: "pr.merged", Subject: "DEV-1", Body: "#3"})
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.ListEvents(ctx, run.ID, 0)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(all) != 2 || all[0] != first || all[1] != second {
		t.Errorf("ListEvents = %+v, want %+v then %+v", all, first, second)
	}
	after, err := s.ListEvents(ctx, run.ID, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 1 || after[0] != second {
		t.Errorf("ListEvents after %d = %+v, want only %+v", first.ID, after, second)
	}
}

// TestRunsNeverSeeEachOther fills two runs with every kind of record, using the
// same names in both, and checks each query for one run returns only its own.
func TestRunsNeverSeeEachOther(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	a, b := mustCreateRun(t, s), mustCreateRun(t, s)
	ids := map[int64]fill{}
	for _, run := range []Run{a, b} {
		ids[run.ID] = fillRun(t, s, run.ID)
	}

	// Each check lists one kind of record for a run and returns the run id
	// every record carries.
	checks := map[string]func(runID int64) ([]int64, error){
		"tickets": func(r int64) ([]int64, error) {
			return runIDs(s.ListTickets(ctx, r))(func(x Ticket) int64 { return x.RunID })
		},
		"sessions": func(r int64) ([]int64, error) {
			return runIDs(s.ListSessions(ctx, r))(func(x Session) int64 { return x.RunID })
		},
		"messages": func(r int64) ([]int64, error) {
			return runIDs(s.ListMessages(ctx, r))(func(x Message) int64 { return x.RunID })
		},
		"inbox": func(r int64) ([]int64, error) {
			return runIDs(s.Inbox(ctx, r, "builder"))(func(x Message) int64 { return x.RunID })
		},
		"tasks": func(r int64) ([]int64, error) {
			return runIDs(s.ListTasks(ctx, r))(func(x Task) int64 { return x.RunID })
		},
		"surfaces": func(r int64) ([]int64, error) {
			return runIDs(s.ListSurfaces(ctx, r))(func(x Surface) int64 { return x.RunID })
		},
		"leases": func(r int64) ([]int64, error) {
			return runIDs(s.ListLeases(ctx, r))(func(x Lease) int64 { return x.RunID })
		},
		"decisions": func(r int64) ([]int64, error) {
			return runIDs(s.ListDecisions(ctx, r))(func(x Decision) int64 { return x.RunID })
		},
		"events": func(r int64) ([]int64, error) {
			return runIDs(s.ListEvents(ctx, r, 0))(func(x Event) int64 { return x.RunID })
		},
		"contract versions": func(r int64) ([]int64, error) {
			return runIDs(s.ListContractVersions(ctx, r, "shared"))(func(x ContractVersion) int64 { return x.RunID })
		},
		"frozen contract": func(r int64) ([]int64, error) {
			c, err := s.FrozenContract(ctx, r, "shared")
			return []int64{c.RunID}, err
		},
		"ticket": func(r int64) ([]int64, error) {
			x, err := s.GetTicket(ctx, r, "DEV-1")
			return []int64{x.RunID}, err
		},
		"session": func(r int64) ([]int64, error) {
			x, err := s.GetSession(ctx, r, ids[r].session)
			return []int64{x.RunID}, err
		},
	}
	for name, list := range checks {
		t.Run(name, func(t *testing.T) {
			for _, run := range []Run{a, b} {
				assertOnlyRun(t, run.ID, list)
			}
		})
	}
}

func assertOnlyRun(t *testing.T, runID int64, list func(int64) ([]int64, error)) {
	t.Helper()
	got, err := list(runID)
	if err != nil {
		t.Fatalf("run %d: %v", runID, err)
	}
	if len(got) == 0 {
		t.Fatalf("run %d: no records, so the check proves nothing", runID)
	}
	for _, id := range got {
		if id != runID {
			t.Errorf("query for run %d returned a record of run %d", runID, id)
		}
	}
}

// TestRunCannotChangeAnotherRunsRecords uses run a's record ids with run b, and
// expects every change to miss rather than touch run a.
func TestRunCannotChangeAnotherRunsRecords(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	a, b := mustCreateRun(t, s), mustCreateRun(t, s)
	fa := fillRun(t, s, a.ID)
	if err := s.SaveSurface(ctx, Surface{RunID: b.ID, Name: "only-b"}); err != nil {
		t.Fatal(err)
	}

	tests := map[string]func() error{
		"mark read":       func() error { return s.MarkRead(ctx, b.ID, fa.message) },
		"update task":     func() error { return s.UpdateTask(ctx, b.ID, fa.task, "done", "x") },
		"set lease state": func() error { return s.SetLeaseState(ctx, b.ID, fa.lease, LeaseReleased, "") },
		"freeze contract": func() error { return s.FreezeContract(ctx, b.ID, "shared", 1) },
		"get session":     func() error { _, err := s.GetSession(ctx, b.ID, fa.session); return err },
	}
	for name, call := range tests {
		t.Run(name, func(t *testing.T) {
			if err := call(); !errors.Is(err, ErrNotFound) {
				t.Errorf("err = %v, want ErrNotFound", err)
			}
		})
	}
	if inbox, _ := s.Inbox(ctx, a.ID, "builder"); len(inbox) != 1 {
		t.Errorf("run a's message was marked read by run b")
	}
	tasks, err := s.ListTasks(ctx, a.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("ListTasks(run a) = %+v, %v; want one task", tasks, err)
	}
	if tasks[0].State != "open" {
		t.Errorf("run a's task was changed by run b: %+v", tasks[0])
	}
	leases, err := s.ListLeases(ctx, a.ID)
	if err != nil || len(leases) != 1 {
		t.Fatalf("ListLeases(run a) = %+v, %v; want one lease", leases, err)
	}
	if leases[0].State != LeaseGranted {
		t.Errorf("run a's lease was changed by run b: %+v", leases[0])
	}
	if _, err := s.RequestLease(ctx, Lease{RunID: a.ID, Surface: "only-b", TicketKey: "DEV-1"}); err == nil {
		t.Error("run a took a lease on run b's surface, want an error")
	}
}

// fill holds the ids fillRun created, for tests that reuse them.
type fill struct {
	message, task, lease int64
	session              string
}

// fillRun stores one record of every kind in a run. Names repeat across
// runs on purpose, so a query that forgets the run id would mix them.
func fillRun(t *testing.T, s *Store, runID int64) fill {
	t.Helper()
	ctx := context.Background()
	var f fill
	f.session = "sess-" + string(rune('a'+runID))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SaveTicket(ctx, Ticket{RunID: runID, Key: "DEV-1", State: "building"}))
	must(s.SaveSession(ctx, Session{ID: f.session, RunID: runID, TicketKey: "DEV-1", Role: "builder", Runtime: "claude-cli"}))
	m, err := s.SendMessage(ctx, Message{RunID: runID, From: "architect", To: "builder", Kind: KindInfo, Body: "hi"})
	must(err)
	task, err := s.CreateTask(ctx, Task{RunID: runID, TicketKey: "DEV-1", Title: "t", Owner: "builder", State: "open"})
	must(err)
	must(s.SaveSurface(ctx, Surface{RunID: runID, Name: "shared", Paths: []string{"x/**"}}))
	lease, err := s.RequestLease(ctx, Lease{RunID: runID, Surface: "shared", TicketKey: "DEV-1"})
	must(err)
	must(s.SetLeaseState(ctx, runID, lease.ID, LeaseGranted, ""))
	_, err = s.ProposeContract(ctx, runID, "shared", "builder", "text")
	must(err)
	must(s.FreezeContract(ctx, runID, "shared", 1))
	_, err = s.RecordDecision(ctx, Decision{RunID: runID, Question: "q", Answer: "a", Tickets: []string{"DEV-1"}})
	must(err)
	_, err = s.AppendEvent(ctx, Event{RunID: runID, Kind: "k", Subject: "DEV-1"})
	must(err)
	f.message, f.task, f.lease = m.ID, task.ID, lease.ID
	return f
}

// runIDs turns a list result into the run ids its records carry.
func runIDs[T any](list []T, err error) func(func(T) int64) ([]int64, error) {
	return func(id func(T) int64) ([]int64, error) {
		if err != nil {
			return nil, err
		}
		out := make([]int64, len(list))
		for i, x := range list {
			out[i] = id(x)
		}
		return out, nil
	}
}

func surfacesEqual(a, b Surface) bool {
	return a.RunID == b.RunID && a.Name == b.Name && slices.Equal(a.Paths, b.Paths) &&
		a.Contract == b.Contract && a.Owner == b.Owner && a.Additive == b.Additive
}
