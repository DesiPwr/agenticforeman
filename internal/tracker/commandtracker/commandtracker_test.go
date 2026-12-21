package commandtracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.Tracker = (*Tracker)(nil)

const criteria = "Build it.\n\n## Acceptance criteria\n\n* It works\n"

// fakeBin is the fake tracker program, built once for the whole package.
var fakeBin string

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "faketracker")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	fakeBin = filepath.Join(dir, "faketracker")
	out, err := exec.CommandContext(context.Background(), "go", "build", "-o", fakeBin, "./testdata/faketracker").CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "build fake tracker: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

type fakeTicket struct {
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Priority    int      `json:"priority"`
	Status      string   `json:"status"`
	Project     string   `json:"project,omitempty"`
	Labels      []string `json:"labels"`
	Comments    []string `json:"comments"`
	Blocks      []string `json:"blocks"`
	Related     []string `json:"related"`
	Parent      string   `json:"parent,omitempty"`
	Assignee    *string  `json:"assignee,omitempty"`
}

type fakeState struct {
	Done    []string     `json:"done"`
	Next    int          `json:"next"`
	Tickets []fakeTicket `json:"tickets"`
}

// open starts a tracker on a fake whose state file holds tickets, with
// FAKE_MODE set to mode.
func open(t *testing.T, mode string, tickets ...fakeTicket) (*Tracker, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.json")
	data, err := json.Marshal(fakeState{Done: []string{"Done"}, Next: 100, Tickets: tickets})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	tr, err := New(Config{
		Program: fakeBin, Args: []string{"-state", path},
		Env: []string{"FAKE_MODE=" + mode, "LINEAR_API_KEY=secret"}, Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return tr, path
}

func readState(t *testing.T, path string) fakeState {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st fakeState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestNewChecksConfig(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{"no program", Config{}},
		{"relative program", Config{Program: "bin/tracker"}},
		{"negative timeout", Config{Program: "/bin/true", Timeout: -time.Second}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := New(tt.cfg); err == nil {
				t.Error("New() = nil error, want one")
			}
		})
	}
}

func TestListReadySortsWithAfmsRules(t *testing.T) {
	tr, _ := open(t, "",
		fakeTicket{Key: "J-1", Title: "ready", Description: criteria, Priority: 2, Status: "Todo"},
		fakeTicket{Key: "J-2", Title: "blocked", Description: criteria, Status: "Todo"},
		fakeTicket{Key: "J-3", Title: "open blocker", Description: criteria, Status: "In Progress", Blocks: []string{"J-2"}},
		fakeTicket{Key: "J-4", Title: "no criteria", Description: "Just do it.", Status: "Todo"},
		fakeTicket{Key: "J-5", Title: "done blocker", Status: "Done", Blocks: []string{"J-6"}},
		fakeTicket{Key: "J-6", Title: "unblocked", Description: criteria, Status: "Todo"},
	)
	set, err := tr.ListReady(context.Background(), tracker.Query{Team: "J", State: "Todo"})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	var ready []string
	for _, r := range set.Ready {
		ready = append(ready, r.Key)
	}
	if !slices.Equal(ready, []string{"J-1", "J-6"}) {
		t.Errorf("ready = %v, want [J-1 J-6] in the program's order", ready)
	}
	if len(set.Blocked) != 1 || set.Blocked[0].Key != "J-2" || !slices.Equal(set.Blocked[0].By, []string{"J-3"}) {
		t.Errorf("blocked = %+v, want J-2 by J-3", set.Blocked)
	}
	if len(set.Held) != 1 || set.Held[0].Key != "J-4" || set.Held[0].Reason != tracker.ReasonNoCriteria {
		t.Errorf("held = %+v, want J-4 for no criteria", set.Held)
	}
	if set.Ready[0].Priority != 2 || set.Ready[0].Title != "ready" {
		t.Errorf("ready[0] = %+v, want title and priority filled", set.Ready[0])
	}
}

// a blocker in a status the pack names as closed without work
// holds nobody, as it will never merge; a blocker still open holds its
// ticket as before.
func TestListReadyFreesTicketsWhoseBlockerClosedWithoutWork(t *testing.T) {
	tr, _ := open(t, "",
		fakeTicket{Key: "J-1", Title: "blocked by a won't do", Description: criteria, Status: "Todo"},
		fakeTicket{Key: "J-2", Title: "question", Status: "WONT DO", Blocks: []string{"J-1", "J-3"}},
		fakeTicket{Key: "J-3", Title: "blocked by both", Description: criteria, Status: "Todo"},
		fakeTicket{Key: "J-4", Title: "open blocker", Status: "In Progress", Blocks: []string{"J-3"}},
	)
	tr.cfg.Closed = []string{"WONT DO"}
	set, err := tr.ListReady(context.Background(), tracker.Query{Team: "J", State: "Todo"})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if len(set.Ready) != 1 || set.Ready[0].Key != "J-1" {
		t.Errorf("ready = %+v, want J-1 alone", set.Ready)
	}
	if len(set.Blocked) != 1 || set.Blocked[0].Key != "J-3" || !slices.Equal(set.Blocked[0].By, []string{"J-4"}) {
		t.Errorf("blocked = %+v, want J-3 by J-4 alone", set.Blocked)
	}
	if !slices.Equal(set.Closed["J-1"], []string{"J-2"}) {
		t.Errorf("closed = %v, want J-1's J-2", set.Closed)
	}
}

func TestGet(t *testing.T) {
	tr, _ := open(t, "", fakeTicket{Key: "J-1", Title: "one", Description: criteria, Priority: 3, Status: "Todo", Labels: []string{"a"}})
	got, err := tr.Get(context.Background(), "J-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := tracker.Ticket{
		ID: "", Key: "J-1", Title: "one", URL: "", Description: criteria, Priority: 3, Status: "Todo", Labels: []string{"a"},
	}
	if got.Key != want.Key || got.Title != want.Title || got.Description != want.Description ||
		got.Priority != want.Priority || got.Status != want.Status || !slices.Equal(got.Labels, want.Labels) {
		t.Errorf("Get = %+v, want %+v", got, want)
	}
}

func TestGetNotFound(t *testing.T) {
	tr, _ := open(t, "")
	_, err := tr.Get(context.Background(), "J-9")
	if !errors.Is(err, tracker.ErrNotFound) {
		t.Fatalf("Get = %v, want ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "no ticket J-9") {
		t.Errorf("error %q does not carry the program's message", err)
	}
}

func TestFailures(t *testing.T) {
	tests := []struct {
		mode string
		want []string
	}{
		{"badjson", []string{"get", "not valid JSON", "last line", "line 4"}},
		{"fail", []string{"get", "exit status 3", "jira said no"}},
		{"refuse", []string{"get", "forbidden", "token cannot write"}},
	}
	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			tr, _ := open(t, tt.mode)
			_, err := tr.Get(context.Background(), "J-1")
			if err == nil {
				t.Fatal("Get = nil error, want one")
			}
			if errors.Is(err, tracker.ErrNotFound) {
				t.Errorf("Get = %v, which wraps ErrNotFound", err)
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %q", err, w)
				}
			}
		})
	}
}

func TestStderrIsCut(t *testing.T) {
	tr, _ := open(t, "badjson")
	_, err := tr.Get(context.Background(), "J-1")
	if err == nil {
		t.Fatal("Get = nil error, want one")
	}
	if strings.Contains(err.Error(), "line 1\n") {
		t.Errorf("error %q keeps the first stderr lines, want only the last few", err)
	}
}

func TestMessageIsCut(t *testing.T) {
	tr, _ := open(t, "longmessage")
	_, err := tr.Get(context.Background(), "J-1")
	if err == nil {
		t.Fatal("Get = nil error, want one")
	}
	if strings.Contains(err.Error(), "message 1\n") {
		t.Errorf("error %q keeps the first message lines, want only the last few", err)
	}
	if !strings.Contains(err.Error(), "last message line") {
		t.Errorf("error %q drops the end of the message", err)
	}
}

func TestTimeout(t *testing.T) {
	tr, _ := open(t, "sleep")
	tr.cfg.Timeout = 200 * time.Millisecond
	start := time.Now()
	_, err := tr.Get(context.Background(), "J-1")
	if err == nil || !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "get") {
		t.Fatalf("Get = %v, want a timeout naming get", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("Get took %s, want it stopped at the timeout", time.Since(start))
	}
}

func TestProgramDoesNotGetAfmsKeys(t *testing.T) {
	tr, _ := open(t, "env")
	_, err := tr.Get(context.Background(), "J-1")
	if err == nil || !strings.Contains(err.Error(), "FAKE_MODE=env") {
		t.Fatalf("Get = %v, want the program's environment", err)
	}
	if strings.Contains(err.Error(), "LINEAR_API_KEY") {
		t.Errorf("program saw LINEAR_API_KEY: %v", err)
	}
}

func TestComment(t *testing.T) {
	tr, path := open(t, "", fakeTicket{Key: "J-1", Status: "Todo"})
	if err := tr.Comment(context.Background(), "J-1", "  hello\n"); err != nil {
		t.Fatalf("Comment: %v", err)
	}
	if got := readState(t, path).Tickets[0].Comments; !slices.Equal(got, []string{"  hello\n"}) {
		t.Errorf("comments = %q, want the body", got)
	}
}

// TestCommentDroppedWithSameText catches a dropped comment whose text matches
// the ticket's previous last comment.
func TestCommentDroppedWithSameText(t *testing.T) {
	tr, _ := open(t, "drop", fakeTicket{Key: "J-1", Status: "Todo", Comments: []string{"first", "hi"}})
	if err := tr.Comment(context.Background(), "J-1", "hi"); !errors.Is(err, tracker.ErrReadBack) {
		t.Errorf("Comment = %v, want ErrReadBack", err)
	}
}

func TestCommentRepeatedText(t *testing.T) {
	tr, path := open(t, "", fakeTicket{Key: "J-1", Status: "Todo", Comments: []string{"hi"}})
	if err := tr.Comment(context.Background(), "J-1", "hi"); err != nil {
		t.Fatalf("Comment: %v", err)
	}
	if got := readState(t, path).Tickets[0].Comments; !slices.Equal(got, []string{"hi", "hi"}) {
		t.Errorf("comments = %q, want both", got)
	}
}

func TestMoveTo(t *testing.T) {
	tr, path := open(t, "", fakeTicket{Key: "J-1", Status: "Todo"})
	if err := tr.MoveTo(context.Background(), "J-1", "In Progress"); err != nil {
		t.Fatalf("MoveTo: %v", err)
	}
	if got := readState(t, path).Tickets[0].Status; got != "In Progress" {
		t.Errorf("status = %q, want In Progress", got)
	}
}

func TestCreate(t *testing.T) {
	tr, path := open(t, "")
	nt := tracker.NewTicket{Team: "J", Project: "P", Status: "Todo", Title: "new", Description: criteria, Priority: 2, Labels: []string{"x", "y"}}
	got, err := tr.Create(context.Background(), nt)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got.Key != "J-101" || got.Title != "new" || got.URL != "https://jira.example/J-101" || got.ID != "id-J-101" {
		t.Errorf("Create = %+v, want J-101 as read back", got)
	}
	st := readState(t, path)
	if len(st.Tickets) != 1 || st.Tickets[0].Project != "P" {
		t.Errorf("state = %+v, want one ticket in project P", st)
	}
}

func TestLink(t *testing.T) {
	for _, kind := range []tracker.LinkKind{tracker.LinkBlocks, tracker.LinkRelates} {
		t.Run(string(kind), func(t *testing.T) {
			tr, _ := open(t, "", fakeTicket{Key: "J-1", Status: "Todo"}, fakeTicket{Key: "J-2", Status: "Todo"})
			if err := tr.Link(context.Background(), "J-1", "J-2", kind); err != nil {
				t.Fatalf("Link: %v", err)
			}
		})
	}
}

func TestUnlink(t *testing.T) {
	// Related runs both ways, so a link kept on J-2 is unlinked too.
	left := map[tracker.LinkKind]func(st fakeState) []string{
		tracker.LinkBlocks:  func(st fakeState) []string { return st.Tickets[0].Blocks },
		tracker.LinkRelates: func(st fakeState) []string { return slices.Concat(st.Tickets[0].Related, st.Tickets[1].Related) },
	}
	for kind, links := range left {
		t.Run(string(kind), func(t *testing.T) {
			tr, path := open(t, "", fakeTicket{Key: "J-1", Status: "Todo", Blocks: []string{"J-2"}, Related: []string{"J-2"}},
				fakeTicket{Key: "J-2", Status: "Todo", Related: []string{"J-1"}})
			for range 2 {
				if err := tr.Unlink(context.Background(), "J-1", "J-2", kind); err != nil {
					t.Fatalf("Unlink: %v", err)
				}
			}
			if got := links(readState(t, path)); len(got) != 0 {
				t.Errorf("%s links left %v, want none", kind, got)
			}
		})
	}
}

func TestUnlinkThatDoesNotLand(t *testing.T) {
	tr, _ := open(t, "drop", fakeTicket{Key: "J-1", Status: "Todo", Blocks: []string{"J-2"}}, fakeTicket{Key: "J-2", Status: "Todo"})
	if err := tr.Unlink(context.Background(), "J-1", "J-2", tracker.LinkBlocks); !errors.Is(err, tracker.ErrReadBack) {
		t.Errorf("Unlink = %v, want ErrReadBack", err)
	}
}

func TestLinkUnknownKind(t *testing.T) {
	tr, _ := open(t, "", fakeTicket{Key: "J-1"}, fakeTicket{Key: "J-2"})
	if err := tr.Link(context.Background(), "J-1", "J-2", "duplicates"); err == nil {
		t.Error("Link with an unknown kind = nil error, want one")
	}
}

func question() tracker.Question {
	return tracker.Question{
		Team: "J", Status: "Todo", Summary: "Q: which one?", Context: "Two ways.",
		Options: []string{"this", "that"}, Recommended: 0, Source: "https://example/review", Blocks: "J-1",
	}
}

func TestFileQuestion(t *testing.T) {
	tr, path := open(t, "", fakeTicket{Key: "J-1", Status: "Todo"})
	got, err := tr.FileQuestion(context.Background(), question())
	if err != nil {
		t.Fatalf("FileQuestion: %v", err)
	}
	if !slices.Equal(got.Labels, []string{tracker.LabelQuestion}) || got.Title != "Q: which one?" {
		t.Errorf("FileQuestion = %+v, want a question ticket", got)
	}
	st := readState(t, path)
	if q := st.Tickets[1]; !slices.Equal(q.Blocks, []string{"J-1"}) {
		t.Errorf("question blocks %v, want [J-1]", q.Blocks)
	}
}

// TestWritesThatDoNotLand runs every write against a program that reports
// success without writing.
func TestWritesThatDoNotLand(t *testing.T) {
	writes := map[string]func(context.Context, *Tracker) error{
		"comment": func(ctx context.Context, tr *Tracker) error { return tr.Comment(ctx, "J-1", "hi") },
		"move_to": func(ctx context.Context, tr *Tracker) error { return tr.MoveTo(ctx, "J-1", "Done") },
		"create": func(ctx context.Context, tr *Tracker) error {
			_, err := tr.Create(ctx, tracker.NewTicket{Title: "t", Description: criteria})
			return err
		},
		"file_question": func(ctx context.Context, tr *Tracker) error {
			_, err := tr.FileQuestion(ctx, question())
			return err
		},
		"link blocks": func(ctx context.Context, tr *Tracker) error {
			return tr.Link(ctx, "J-1", "J-2", tracker.LinkBlocks)
		},
		"link related": func(ctx context.Context, tr *Tracker) error {
			return tr.Link(ctx, "J-1", "J-2", tracker.LinkRelates)
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			tr, _ := open(t, "drop", fakeTicket{Key: "J-1", Status: "Todo"}, fakeTicket{Key: "J-2", Status: "Todo"})
			if err := write(context.Background(), tr); !errors.Is(err, tracker.ErrReadBack) {
				t.Errorf("%s = %v, want ErrReadBack", name, err)
			}
		})
	}
}

// TestMatches catches a program that stores a ticket other than the one asked
// for. Ends of the description may be trimmed and labels reordered.
func TestMatches(t *testing.T) {
	want := tracker.NewTicket{Status: "Todo", Title: "t", Description: criteria, Priority: 2, Labels: []string{"a", "b"}}
	tests := []struct {
		name   string
		change func(*tracker.Ticket)
		ok     bool
	}{
		{"same", func(*tracker.Ticket) {}, true},
		{"title", func(g *tracker.Ticket) { g.Title = "u" }, false},
		{"description", func(g *tracker.Ticket) { g.Description = "other" }, false},
		{"priority", func(g *tracker.Ticket) { g.Priority = 1 }, false},
		{"status", func(g *tracker.Ticket) { g.Status = "Done" }, false},
		{"labels", func(g *tracker.Ticket) { g.Labels = []string{"a"} }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tracker.Ticket{Status: "Todo", Title: "t", Description: criteria + "\n", Priority: 2, Labels: []string{"b", "a"}}
			tt.change(&got)
			err := matches(got, want)
			if tt.ok && err != nil {
				t.Errorf("matches = %v, want nil", err)
			}
			if !tt.ok && !errors.Is(err, tracker.ErrReadBack) {
				t.Errorf("matches = %v, want ErrReadBack", err)
			}
		})
	}
	if err := matches(tracker.Ticket{Status: "Backlog", Title: "t"}, tracker.NewTicket{Title: "t"}); err != nil {
		t.Errorf("matches with no status asked = %v, want nil", err)
	}
}

func TestWritesReportNotFound(t *testing.T) {
	tr, _ := open(t, "")
	if err := tr.Comment(context.Background(), "J-9", "hi"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("Comment = %v, want ErrNotFound", err)
	}
	if err := tr.MoveTo(context.Background(), "J-9", "Done"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("MoveTo = %v, want ErrNotFound", err)
	}
	if err := tr.Link(context.Background(), "J-9", "J-8", tracker.LinkBlocks); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("Link = %v, want ErrNotFound", err)
	}
}

func TestContextCancelled(t *testing.T) {
	tr, _ := open(t, "sleep")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tr.Get(ctx, "J-1"); !errors.Is(err, context.Canceled) {
		t.Errorf("Get = %v, want context.Canceled", err)
	}
}
