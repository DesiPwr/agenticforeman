package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestProjectsAreKeptByName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	if _, err := s.GetProject(ctx, "afm"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetProject before any: %v, want ErrNotFound", err)
	}
	p, err := s.CreateProject(ctx, Project{Name: "afm", Pack: "/p", Options: `{"Repo":"/r"}`})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if p.CreatedAt.IsZero() || !p.UpdatedAt.Equal(p.CreatedAt) {
		t.Fatalf("created %+v, want its times stamped", p)
	}
	if _, err := s.CreateProject(ctx, Project{Name: "afm", Options: `{}`}); !errors.Is(err, ErrExists) {
		t.Fatalf("a second afm: %v, want ErrExists", err)
	}
	if _, err := s.CreateProject(ctx, Project{Name: "web", Options: `{}`}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetProject(ctx, "afm")
	if err != nil || got != p {
		t.Fatalf("GetProject = %+v, %v; want %+v", got, err, p)
	}
	all, err := s.ListProjects(ctx)
	if err != nil || len(all) != 2 || all[0].Name != "afm" || all[1].Name != "web" {
		t.Fatalf("ListProjects = %+v, %v; want afm then web", all, err)
	}
	if p.Version != 1 {
		t.Fatalf("a new project's version = %d, want 1", p.Version)
	}
	up, err := s.UpdateProject(ctx, "afm", 1, "/p2", `{"Repo":"/r","Builders":3}`, "ann", `[{"field":"builders"}]`)
	if err != nil || up.Options != `{"Repo":"/r","Builders":3}` || up.UpdatedBy != "ann" || up.Pack != "/p2" || up.Version != 2 {
		t.Fatalf("UpdateProject = %+v, %v", up, err)
	}
	if got, _ := s.GetProject(ctx, "afm"); got.Pack != "/p2" {
		t.Fatalf("pack after the update = %q, want /p2", got.Pack)
	}
	if _, err := s.UpdateProject(ctx, "nope", 1, "", `{}`, "ann", `[]`); !errors.Is(err, ErrNotFound) {
		t.Fatalf("updating a missing project: %v, want ErrNotFound", err)
	}
}

// Each kept change is in the project's history, and one worked out from a
// version since changed is refused and kept nowhere.
func TestProjectChangesAreKeptAndStaleOnesRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	for _, name := range []string{"afm", "web"} {
		if _, err := s.CreateProject(ctx, Project{Name: name, Options: `{}`}); err != nil {
			t.Fatal(err)
		}
	}
	if h, err := s.ListProjectChanges(ctx, "afm"); err != nil || len(h) != 0 {
		t.Fatalf("history before any change = %+v, %v; want none", h, err)
	}
	mustUpdateProject(t, s, "afm", 1, `{"Builders":3}`, "ann", `[{"field":"builders","to":"3"}]`)
	mustUpdateProject(t, s, "web", 1, `{"QA":1}`, "bob", `[{"field":"qa"}]`)
	// bob also read version 1 of afm, so his change would undo ann's.
	if _, err := s.UpdateProject(ctx, "afm", 1, "", `{"QA":2}`, "bob", `[{"field":"qa"}]`); !errors.Is(err, ErrStale) {
		t.Fatalf("a change from a stale version: %v, want ErrStale", err)
	}
	got, _ := s.GetProject(ctx, "afm")
	if got.Options != `{"Builders":3}` || got.Version != 2 || got.UpdatedBy != "ann" {
		t.Fatalf("afm after the stale change = %+v; want ann's change alone", got)
	}
	mustUpdateProject(t, s, "afm", 2, `{"Builders":3,"QA":2}`, "bob", `[{"field":"qa","to":"2"}]`)
	h, err := s.ListProjectChanges(ctx, "afm")
	if err != nil || len(h) != 2 {
		t.Fatalf("afm's history = %+v, %v; want two changes", h, err)
	}
	if h[0].By != "ann" || h[0].Changes != `[{"field":"builders","to":"3"}]` || h[0].Project != "afm" || h[0].CreatedAt.IsZero() ||
		h[1].By != "bob" || h[1].ID <= h[0].ID {
		t.Fatalf("afm's history = %+v; want ann's change, then bob's", h)
	}
	if _, err := s.ListProjectChanges(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("history of a missing project: %v, want ErrNotFound", err)
	}
}

func mustUpdateProject(t *testing.T, s *Store, name string, version int64, options, by, changes string) {
	t.Helper()
	if _, err := s.UpdateProject(context.Background(), name, version, "", options, by, changes); err != nil {
		t.Fatal(err)
	}
}

// Of changes made at once from one version, exactly one is kept.
func TestConcurrentProjectChangesKeepOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	if _, err := s.CreateProject(ctx, Project{Name: "afm", Options: `{}`}); err != nil {
		t.Fatal(err)
	}
	const n = 8
	errs := make(chan error, n)
	for i := range n {
		go func() {
			_, err := s.UpdateProject(ctx, "afm", 1, "", fmt.Sprintf(`{"Builders":%d}`, i), "ann", `[]`)
			errs <- err
		}()
	}
	kept := 0
	for range n {
		switch err := <-errs; {
		case err == nil:
			kept++
		case !errors.Is(err, ErrStale):
			t.Fatalf("a concurrent change: %v, want kept or ErrStale", err)
		}
	}
	h, err := s.ListProjectChanges(ctx, "afm")
	if kept != 1 || err != nil || len(h) != 1 {
		t.Fatalf("%d kept, history %+v, %v; want one change kept and recorded", kept, h, err)
	}
}

func TestRunLogIsPagedPerRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run, other := mustCreateRun(t, s), mustCreateRun(t, s)
	for _, l := range []LogLine{
		{RunID: run.ID, Level: "INFO", Message: "started", Attrs: `{"ticket":"DEV-1"}`},
		{RunID: other.ID, Level: "INFO", Message: "elsewhere"},
		{RunID: run.ID, Level: "WARN", Message: "slow"},
		{RunID: run.ID, Level: "ERROR", Message: "failed"},
	} {
		if _, err := s.AppendLog(ctx, l); err != nil {
			t.Fatalf("AppendLog: %v", err)
		}
	}
	first, err := s.ListLogs(ctx, run.ID, LogFilter{}, 0, 2)
	if err != nil || len(first) != 2 || first[0].Message != "started" || first[1].Level != "WARN" {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	if first[0].Attrs != `{"ticket":"DEV-1"}` || first[0].CreatedAt.IsZero() {
		t.Fatalf("line %+v lost its attributes or time", first[0])
	}
	rest, err := s.ListLogs(ctx, run.ID, LogFilter{}, first[1].ID, 2)
	if err != nil || len(rest) != 1 || rest[0].Message != "failed" {
		t.Fatalf("second page = %+v, %v", rest, err)
	}
	if _, err := s.AppendLog(ctx, LogLine{RunID: 99, Message: "x"}); err == nil {
		t.Fatal("a log line for no run: want an error")
	}
}

func TestRunLogIsFilteredByLevelAndTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	for _, l := range []LogLine{
		{RunID: run.ID, Level: "INFO", Message: "started", Attrs: `{"ticket":"DEV-1"}`},
		{RunID: run.ID, Level: "WARN", Message: "slow", Attrs: `{"ticket":"DEV-1"}`},
		{RunID: run.ID, Level: "WARN", Message: "other", Attrs: `{"ticket":"DEV-2"}`},
		{RunID: run.ID, Level: "ERROR", Message: "failed"},
		{RunID: run.ID, Level: "ERROR", Message: "broke", Attrs: `{"ticket":"DEV-1"}`},
	} {
		if _, err := s.AppendLog(ctx, l); err != nil {
			t.Fatalf("AppendLog: %v", err)
		}
	}
	tests := []struct {
		name  string
		f     LogFilter
		after int64
		limit int
		want  []string
	}{
		{"levels", LogFilter{Levels: []string{"WARN", "ERROR"}}, 0, 10, []string{"slow", "other", "failed", "broke"}},
		{"ticket", LogFilter{Ticket: "DEV-1"}, 0, 10, []string{"started", "slow", "broke"}},
		{"both", LogFilter{Levels: []string{"WARN", "ERROR"}, Ticket: "DEV-1"}, 0, 10, []string{"slow", "broke"}},
		{"both, one at a time", LogFilter{Levels: []string{"WARN", "ERROR"}, Ticket: "DEV-1"}, 0, 1, []string{"slow"}},
		{"no such ticket", LogFilter{Ticket: "DEV-9"}, 0, 10, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.ListLogs(ctx, run.ID, tt.f, tt.after, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			var msgs []string
			for _, l := range got {
				msgs = append(msgs, l.Message)
			}
			if !slices.Equal(msgs, tt.want) {
				t.Fatalf("messages = %v, want %v", msgs, tt.want)
			}
		})
	}
}

// recordSessions saves builder b-1 and reviewer r-1 on DEV-1 in run, and
// b-1 again in other; then, a minute later, two turns of b-1 in run.
func recordSessions(t *testing.T, s *Store, run, other int64) {
	t.Helper()
	ctx := context.Background()
	for _, sess := range []Session{
		{ID: "b-1", RunID: run, TicketKey: "DEV-1", Role: "builder", Runtime: "claude-cli"},
		{ID: "r-1", RunID: run, TicketKey: "DEV-1", Role: "reviewer", Runtime: "claude-cli"},
		{ID: "b-2", RunID: run, TicketKey: "DEV-2", Role: "builder", Runtime: "claude-cli"},
		{ID: "b-1", RunID: other, TicketKey: "DEV-1", Role: "builder", Runtime: "claude-cli"},
	} {
		if err := s.SaveSession(ctx, sess); err != nil {
			t.Fatal(err)
		}
	}
	s.now = func() time.Time { return fixedNow.Add(time.Minute) }
	for _, u := range []TurnUsage{
		{RunID: run, Role: "builder", Ticket: "DEV-1", Session: "b-1", Tokens: Tokens{Input: 10, CostUSD: 1}},
		{RunID: run, Role: "builder", Ticket: "DEV-1", Session: "b-1", Tokens: Tokens{Input: 5, Output: 2, CostUSD: 0.5}},
		{RunID: other, Role: "builder", Ticket: "DEV-1", Session: "b-1", Tokens: Tokens{Input: 1000}},
	} {
		if _, err := s.RecordTurnUsage(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AppendEvent(ctx, Event{RunID: run, Kind: "agent_text", Subject: "builder-DEV-1", Session: "b-1", Body: "{}"}); err != nil {
		t.Fatal(err)
	}
}

func TestTicketSessionsSumTheirTurns(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	run, other := mustCreateRun(t, s), mustCreateRun(t, s)
	recordSessions(t, s, run.ID, other.ID)
	got, err := s.TicketSessions(context.Background(), run.ID, "DEV-1")
	if err != nil {
		t.Fatalf("TicketSessions: %v", err)
	}
	if len(got) != 2 || got[0].ID != "b-1" || got[1].ID != "r-1" {
		t.Fatalf("TicketSessions = %+v; want b-1 then r-1 of this run", got)
	}
	b := got[0]
	if b.Turns != 2 || b.Tokens != (Tokens{Input: 15, Output: 2, CostUSD: 1.5}) || b.Role != "builder" {
		t.Fatalf("builder session = %+v; want two turns summed", b)
	}
	if !b.CreatedAt.Equal(fixedNow) || !b.EndedAt.Equal(fixedNow.Add(time.Minute)) {
		t.Fatalf("builder session started %v, ended %v; want its last turn a minute later", b.CreatedAt, b.EndedAt)
	}
	if r := got[1]; r.Turns != 0 || !r.EndedAt.Equal(r.CreatedAt) {
		t.Fatalf("reviewer session with no turns = %+v; want it ended when it started", r)
	}
}

func TestSessionOutputIsItsAgentEventsPaged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	if _, err := s.SessionRecorded(ctx, "b-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SessionRecorded before any: %v, want ErrNotFound", err)
	}
	if err := s.SaveSession(ctx, Session{ID: "b-1", RunID: run.ID, TicketKey: "DEV-1", Role: "builder"}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []Event{
		{RunID: run.ID, Kind: "agent_session", Session: "b-1", Body: "{}"},
		{RunID: run.ID, Kind: "agent_text", Session: "b-1", Body: `{"text":"one"}`},
		{RunID: run.ID, Kind: "agent_text", Session: "b-2", Body: `{"text":"other"}`},
		{RunID: run.ID, Kind: "agent_tool_use", Session: "b-1", Body: `{"tool":"Read"}`},
		{RunID: run.ID, Kind: "agent_turn_end", Session: "b-1", Body: `{"text":"done"}`},
	} {
		if _, err := s.AppendEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := s.SessionRecorded(ctx, "b-1"); err != nil || !ok {
		t.Fatalf("SessionRecorded = %v, %v", ok, err)
	}
	kinds := []string{"agent_text", "agent_tool_use", "agent_turn_end"}
	page, err := s.SessionEvents(ctx, "b-1", 0, 2, kinds...)
	if err != nil || len(page) != 2 || page[0].Body != `{"text":"one"}` || page[1].Body != `{"tool":"Read"}` {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	if page[0].Session != "b-1" {
		t.Fatalf("event %+v lost its session", page[0])
	}
	rest, err := s.SessionEvents(ctx, "b-1", page[1].ID, 2, kinds...)
	if err != nil || len(rest) != 1 || rest[0].Kind != "agent_turn_end" {
		t.Fatalf("second page = %+v, %v", rest, err)
	}
}
