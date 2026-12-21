package filetracker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ tracker.Tracker = (*Tracker)(nil)

const criteria = "Build it.\n\n## Acceptance criteria\n\n* It works\n"

func testConfig() Config {
	return Config{Prefix: "T", Statuses: []string{"Todo", "In Progress", "Done"}, Done: []string{"Done"}}
}

func open(t *testing.T) (*Tracker, string) {
	t.Helper()
	dir := t.TempDir()
	tr, err := New(dir, testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return tr, dir
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func create(t *testing.T, tr *Tracker, title, desc string, priority int) tracker.Ticket {
	t.Helper()
	got, err := tr.Create(context.Background(), tracker.NewTicket{
		Project: "P", Status: "Todo", Title: title, Description: desc, Priority: priority,
	})
	if err != nil {
		t.Fatalf("Create %q: %v", title, err)
	}
	return got
}

func TestNewRefusesBadConfig(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Config)
		want   string
	}{
		{name: "no prefix", change: func(c *Config) { c.Prefix = "" }, want: "prefix"},
		{name: "prefix with a dash", change: func(c *Config) { c.Prefix = "A-B" }, want: "prefix"},
		{name: "no statuses", change: func(c *Config) { c.Statuses = nil }, want: "statuses"},
		{name: "done status unknown", change: func(c *Config) { c.Done = []string{"Shipped"} }, want: `"Shipped"`},
		{name: "status over two lines", change: func(c *Config) { c.Statuses = append(c.Statuses, "In\nReview") }, want: "one non-blank line"},
		{name: "blank status", change: func(c *Config) { c.Statuses = append(c.Statuses, " ") }, want: "one non-blank line"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := testConfig()
			tt.change(&cfg)
			_, err := New(t.TempDir(), cfg)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want one mentioning %q", err, tt.want)
			}
		})
	}
	if _, err := New(filepath.Join(t.TempDir(), "missing"), testConfig()); err == nil {
		t.Error("New on a missing directory succeeded, want an error")
	}
}

func TestCreateAndGet(t *testing.T) {
	tr, dir := open(t)
	ctx := context.Background()
	first := create(t, tr, "First", criteria, 2)
	second, err := tr.Create(ctx, tracker.NewTicket{
		Status: "Todo", Title: "Second", Description: "x", Labels: []string{"kernel", "afm"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if first.Key != "T-1" || second.Key != "T-2" {
		t.Errorf("keys = %s, %s, want T-1, T-2", first.Key, second.Key)
	}
	got, err := tr.Get(ctx, "T-2")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := tracker.Ticket{
		ID: "T-2", Key: "T-2", Title: "Second", URL: filepath.Join(dir, "T-2.md"),
		Description: "x", Status: "Todo", Labels: []string{"kernel", "afm"}, Unassigned: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Get() =\n%+v\nwant\n%+v", got, want)
	}
	if !reflect.DeepEqual(second, want) {
		t.Errorf("Create() returned %+v, want the read-back ticket %+v", second, want)
	}
	if tracker.Criteria(first.Description) != "* It works" {
		t.Errorf("criteria lost on the way through: %q", first.Description)
	}
}

func TestCreateRefuses(t *testing.T) {
	tr, dir := open(t)
	tests := []struct {
		name string
		nt   tracker.NewTicket
		want string
	}{
		{name: "unknown status", nt: tracker.NewTicket{Title: "x", Status: "Shipped"}, want: `no status "Shipped"`},
		{name: "other team", nt: tracker.NewTicket{Team: "DEV", Title: "x", Status: "Todo"}, want: `team "DEV"`},
		{name: "no title", nt: tracker.NewTicket{Status: "Todo"}, want: "title"},
		{name: "title over two lines", nt: tracker.NewTicket{Title: "a\nb", Status: "Todo"}, want: "title"},
		{name: "label with a comma", nt: tracker.NewTicket{Title: "x", Status: "Todo", Labels: []string{"a,b"}}, want: "label"},
		{name: "label over two lines", nt: tracker.NewTicket{Title: "x", Status: "Todo", Labels: []string{"a\nb"}}, want: "label"},
		{name: "project over two lines", nt: tracker.NewTicket{Project: "P\nstatus: Done", Title: "x", Status: "Todo"}, want: "project"},
		{name: "project with a carriage return", nt: tracker.NewTicket{Project: "P\r", Title: "x", Status: "Todo"}, want: "project"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tr.Create(context.Background(), tt.nt)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want one mentioning %q", err, tt.want)
			}
		})
	}
	// A refused ticket is refused before anything is written.
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("directory holds %v (err %v), want nothing written", entries, err)
	}
}

func TestCreateDefaultsToFirstStatus(t *testing.T) {
	tr, _ := open(t)
	got, err := tr.Create(context.Background(), tracker.NewTicket{Team: "T", Title: "x"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got.Status != "Todo" {
		t.Errorf("status = %q, want the first configured status", got.Status)
	}
}

func TestGetMissing(t *testing.T) {
	tr, _ := open(t)
	for _, key := range []string{"T-9", "../etc/passwd", "X-1"} {
		if _, err := tr.Get(context.Background(), key); !errors.Is(err, tracker.ErrNotFound) {
			t.Errorf("Get(%q) err = %v, want ErrNotFound", key, err)
		}
	}
}

func TestGetRefusesBrokenFiles(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{name: "no front matter", body: "just text", want: "front matter"},
		{name: "unclosed front matter", body: "---\ntitle: x\n", want: "front matter"},
		{name: "unknown field", body: "---\ntitle: x\nstatus: Todo\nowner: me\n---\n", want: `"owner"`},
		{name: "line without a colon", body: "---\ntitle x\n---\n", want: "title x"},
		{name: "priority not a number", body: "---\ntitle: x\nstatus: Todo\npriority: high\n---\n", want: "priority"},
		{name: "unknown status", body: "---\ntitle: x\nstatus: Shipped\n---\n", want: `"Shipped"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, dir := open(t)
			writeFile(t, dir, "T-1.md", tt.body)
			_, err := tr.Get(context.Background(), "T-1")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want one mentioning %q", err, tt.want)
			}
		})
	}
}

// a blocker in a status named closed without work holds nobody,
// and the list says so; a blocker in another status still holds.
func TestClosedBlockerHoldsNobody(t *testing.T) {
	cfg := testConfig()
	cfg.AnyStatus, cfg.Closed = true, []string{"WONT DO"}
	dir := t.TempDir()
	tr, err := New(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "T-1.md", "---\ntitle: Question\nstatus: WONT DO\n---\n"+criteria)
	writeFile(t, dir, "T-2.md", "---\ntitle: Now\nstatus: Todo\nblocked_by: T-1\n---\n"+criteria)
	writeFile(t, dir, "T-3.md", "---\ntitle: Open\nstatus: Backlog\n---\n"+criteria)
	writeFile(t, dir, "T-4.md", "---\ntitle: Both\nstatus: Todo\nblocked_by: T-1, T-3\n---\n"+criteria)
	set, err := tr.ListReady(context.Background(), tracker.Query{State: "Todo"})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if !reflect.DeepEqual(keys(set.Ready), []string{"T-2"}) || len(set.Blocked) != 1 || !reflect.DeepEqual(set.Blocked[0].By, []string{"T-3"}) {
		t.Errorf("ready %v, blocked %+v; want T-2 ready and T-4 blocked by T-3 alone", keys(set.Ready), set.Blocked)
	}
	if !reflect.DeepEqual(set.Closed, map[string][]string{"T-2": {"T-1"}, "T-4": {"T-1"}}) {
		t.Errorf("closed = %v, want T-1 for T-2 and T-4", set.Closed)
	}
}

// A pack names only the statuses afm moves tickets to; a team's tickets may
// sit in others, such as Backlog, and must not break the list.
func TestAnyStatusReadsTicketsInOtherStatuses(t *testing.T) {
	cfg := testConfig()
	cfg.AnyStatus = true
	dir := t.TempDir()
	tr, err := New(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	writeFile(t, dir, "T-1.md", "---\ntitle: Later\nstatus: Backlog\n---\n"+criteria)
	writeFile(t, dir, "T-2.md", "---\ntitle: Now\nstatus: Todo\nblocked_by: T-1\n---\n"+criteria)
	got, err := tr.Get(ctx, "T-1")
	if err != nil || got.Status != "Backlog" {
		t.Fatalf("Get = %+v, %v; want T-1 in Backlog", got, err)
	}
	set, err := tr.ListReady(ctx, tracker.Query{State: "Todo"})
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if len(set.Blocked) != 1 || set.Blocked[0].Key != "T-2" {
		t.Errorf("blocked = %+v, want T-2 blocked by T-1 in Backlog", set.Blocked)
	}
	if err := tr.MoveTo(ctx, "T-1", "Todo"); err != nil {
		t.Errorf("MoveTo out of Backlog: %v", err)
	}
	if err := tr.MoveTo(ctx, "T-1", "Backlog"); err == nil {
		t.Error("MoveTo a status afm was not given succeeded, want an error")
	}
	writeFile(t, dir, "T-3.md", "---\ntitle: No status\n---\n")
	if _, err := tr.Get(ctx, "T-3"); err == nil {
		t.Error("Get of a ticket with no status succeeded, want an error")
	}
	if s, _ := tr.Statuses(ctx, ""); !reflect.DeepEqual(s, cfg.Statuses) {
		t.Errorf("Statuses = %v, want the configured %v", s, cfg.Statuses)
	}
}

func TestHandWrittenTicket(t *testing.T) {
	tr, dir := open(t)
	writeFile(t, dir, "T-7.md", "---\r\ntitle: Written by hand\r\nstatus: Todo\r\nproject: P\r\n"+
		"priority: 1\r\nlabels: a, b\r\nblocked_by: T-3\r\n---\r\n"+strings.ReplaceAll(criteria, "\n", "\r\n"))
	got, err := tr.Get(context.Background(), "T-7")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Title != "Written by hand" || got.Priority != 1 || !reflect.DeepEqual(got.Labels, []string{"a", "b"}) {
		t.Errorf("Get() = %+v", got)
	}
	if !tracker.HasCriteria(got.Description) {
		t.Errorf("criteria not found in %q", got.Description)
	}
	next := create(t, tr, "Next", "x", 0)
	if next.Key != "T-8" {
		t.Errorf("next key = %s, want T-8 after a hand-written T-7", next.Key)
	}
}

func TestListReady(t *testing.T) {
	tr, dir := open(t)
	ctx := context.Background()
	low := create(t, tr, "Low", criteria, 4)
	none := create(t, tr, "No priority", criteria, 0)
	urgent := create(t, tr, "Urgent", criteria, 1)
	held := create(t, tr, "No criteria", "Just prose.", 1)
	blocker := create(t, tr, "Blocker", criteria, 2)
	blocked := create(t, tr, "Blocked", criteria, 2)
	if err := tr.Link(ctx, blocker.Key, blocked.Key, tracker.LinkBlocks); err != nil {
		t.Fatalf("Link: %v", err)
	}
	writeFile(t, dir, "notes.txt", "not a ticket")
	writeFile(t, dir, "T-1.comments.md", "not a ticket either")
	other, err := tr.Create(ctx, tracker.NewTicket{Project: "Other", Status: "Todo", Title: "Elsewhere", Description: criteria})
	if err != nil {
		t.Fatal(err)
	}

	q := tracker.Query{Team: "T", Project: "P", State: "Todo"}
	set, err := tr.ListReady(ctx, q)
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if got, want := keys(set.Ready), []string{urgent.Key, blocker.Key, low.Key, none.Key}; !reflect.DeepEqual(got, want) {
		t.Errorf("ready = %v, want %v (priority order, no priority last)", got, want)
	}
	if len(set.Held) != 1 || set.Held[0].Key != held.Key || set.Held[0].Reason != tracker.ReasonNoCriteria {
		t.Errorf("held = %+v, want %s for missing criteria", set.Held, held.Key)
	}
	if len(set.Blocked) != 1 || set.Blocked[0].Key != blocked.Key || !reflect.DeepEqual(set.Blocked[0].By, []string{blocker.Key}) {
		t.Errorf("blocked = %+v, want %s blocked by %s", set.Blocked, blocked.Key, blocker.Key)
	}
	for _, tk := range set.Ready {
		if tk.Key == other.Key {
			t.Errorf("%s from another project is listed", other.Key)
		}
	}

	if err := tr.MoveTo(ctx, blocker.Key, "Done"); err != nil {
		t.Fatalf("MoveTo: %v", err)
	}
	set, err = tr.ListReady(ctx, q)
	if err != nil {
		t.Fatalf("ListReady: %v", err)
	}
	if !contains(keys(set.Ready), blocked.Key) {
		t.Errorf("%s is not ready once its blocker is done: %+v", blocked.Key, set)
	}
}

func TestListReadyRefuses(t *testing.T) {
	t.Run("another team", func(t *testing.T) {
		tr, _ := open(t)
		if _, err := tr.ListReady(context.Background(), tracker.Query{Team: "DEV", State: "Todo"}); err == nil {
			t.Error("ListReady for another team succeeded, want an error")
		}
	})
	t.Run("a broken ticket file", func(t *testing.T) {
		// Skipping it could drop a blocker and make a blocked ticket ready.
		tr, dir := open(t)
		writeFile(t, dir, "T-1.md", "broken")
		if _, err := tr.ListReady(context.Background(), tracker.Query{State: "Todo"}); err == nil {
			t.Error("ListReady over a broken file succeeded, want an error")
		}
	})
	t.Run("a blocker that does not exist", func(t *testing.T) {
		tr, dir := open(t)
		writeFile(t, dir, "T-1.md", "---\ntitle: x\nstatus: Todo\nblocked_by: T-9\n---\n"+criteria)
		if _, err := tr.ListReady(context.Background(), tracker.Query{State: "Todo"}); !errors.Is(err, tracker.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound for the missing blocker", err)
		}
	})
}

func TestMoveTo(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	tk := create(t, tr, "Move me", criteria, 0)
	if err := tr.MoveTo(ctx, tk.Key, "In Progress"); err != nil {
		t.Fatalf("MoveTo: %v", err)
	}
	if got, _ := tr.Get(ctx, tk.Key); got.Status != "In Progress" {
		t.Errorf("status = %q, want In Progress", got.Status)
	}
	if err := tr.MoveTo(ctx, tk.Key, "In Progress"); err != nil {
		t.Errorf("MoveTo where it already is: %v", err)
	}
	err := tr.MoveTo(ctx, tk.Key, "Ready for QA")
	if err == nil || !strings.Contains(err.Error(), `no status "Ready for QA" (have: Todo, In Progress, Done)`) {
		t.Errorf("err = %v, want the unknown status named with the ones that exist", err)
	}
	if err := tr.MoveTo(ctx, "T-99", "Done"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestComment(t *testing.T) {
	tr, dir := open(t)
	ctx := context.Background()
	tk := create(t, tr, "Talk about me", criteria, 0)
	for _, body := range []string{"PR opened", "Second\n\n* with a list\n"} {
		if err := tr.Comment(ctx, tk.Key, body); err != nil {
			t.Fatalf("Comment: %v", err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, tk.Key+".comments.md"))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(data); !strings.Contains(s, "PR opened") || !strings.Contains(s, "* with a list") {
		t.Errorf("comments file = %q", s)
	}
	if got, _ := tr.Get(ctx, tk.Key); got.Description != criteria {
		t.Errorf("comment changed the description: %q", got.Description)
	}
	if err := tr.Comment(ctx, "T-99", "x"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestLink(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	a := create(t, tr, "A", criteria, 0)
	b := create(t, tr, "B", criteria, 0)
	for range 2 {
		if err := tr.Link(ctx, a.Key, b.Key, tracker.LinkBlocks); err != nil {
			t.Fatalf("Link blocks: %v", err)
		}
		if err := tr.Link(ctx, a.Key, b.Key, tracker.LinkRelates); err != nil {
			t.Fatalf("Link related: %v", err)
		}
	}
	tk, err := tr.read(b.Key)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tk.blockedBy, []string{a.Key}) {
		t.Errorf("blocked_by = %v, want %s once", tk.blockedBy, a.Key)
	}
	tk, _ = tr.read(a.Key)
	if !reflect.DeepEqual(tk.related, []string{b.Key}) {
		t.Errorf("related = %v, want %s once", tk.related, b.Key)
	}

	tests := []struct {
		name     string
		from, to string
		kind     tracker.LinkKind
		want     error
	}{
		{name: "missing from", from: "T-99", to: b.Key, kind: tracker.LinkBlocks, want: tracker.ErrNotFound},
		{name: "missing to", from: a.Key, to: "T-99", kind: tracker.LinkBlocks, want: tracker.ErrNotFound},
		{name: "to itself", from: a.Key, to: a.Key, kind: tracker.LinkBlocks},
		{name: "unknown kind", from: a.Key, to: b.Key, kind: "duplicate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tr.Link(ctx, tt.from, tt.to, tt.kind)
			if err == nil || (tt.want != nil && !errors.Is(err, tt.want)) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

// A related link made from the other ticket's side is the same link, so it
// is not added again.
func TestLinkRelatedFromTheOtherSide(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	a := create(t, tr, "A", criteria, 0)
	b := create(t, tr, "B", criteria, 0)
	if err := tr.Link(ctx, a.Key, b.Key, tracker.LinkRelates); err != nil {
		t.Fatalf("Link: %v", err)
	}
	if err := tr.Link(ctx, b.Key, a.Key, tracker.LinkRelates); err != nil {
		t.Fatalf("Link from the other side: %v", err)
	}
	if tk, _ := tr.read(b.Key); len(tk.related) != 0 {
		t.Errorf("related on %s = %v, want none: the link is already on %s", b.Key, tk.related, a.Key)
	}
}

func TestFileQuestionHoldsItsTicket(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	story := create(t, tr, "Story", criteria, 1)
	q, err := tr.FileQuestion(ctx, tracker.Question{
		Project: "P", Status: "Todo", Summary: "Q: Which currency?", Context: "Unsaid.",
		Options: []string{"Euro"}, Source: "review.md", Blocks: story.Key,
	})
	if err != nil {
		t.Fatalf("FileQuestion: %v", err)
	}
	if !reflect.DeepEqual(q.Labels, []string{tracker.LabelQuestion}) {
		t.Errorf("labels = %v, want the question label", q.Labels)
	}
	set, err := tr.ListReady(ctx, tracker.Query{Project: "P", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Ready) != 0 || len(set.Held) != 1 || set.Held[0].Key != q.Key {
		t.Errorf("ready = %v held = %+v, want nothing ready and the question held", keys(set.Ready), set.Held)
	}
	if len(set.Blocked) != 1 || set.Blocked[0].Key != story.Key {
		t.Errorf("blocked = %+v, want %s waiting on the question", set.Blocked, story.Key)
	}
}

func TestARelatedQuestionLeavesItsTicketReady(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	story := create(t, tr, "Story", criteria, 1)
	if _, err := tr.FileQuestion(ctx, tracker.Question{
		Project: "P", Status: "Todo", Summary: "Q: File a follow-up?", Context: "Asked.",
		Options: []string{"Yes"}, Source: "afm run", Blocks: story.Key, Link: tracker.LinkRelates,
	}); err != nil {
		t.Fatalf("FileQuestion: %v", err)
	}
	set, err := tr.ListReady(ctx, tracker.Query{Project: "P", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Blocked) != 0 || len(set.Ready) != 1 || set.Ready[0].Key != story.Key {
		t.Errorf("ready = %v blocked = %+v, want %s ready", keys(set.Ready), set.Blocked, story.Key)
	}
}

func TestUnlink(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	a := create(t, tr, "A", criteria, 0)
	b := create(t, tr, "B", criteria, 0)
	for _, kind := range []tracker.LinkKind{tracker.LinkBlocks, tracker.LinkRelates} {
		if err := tr.Link(ctx, a.Key, b.Key, kind); err != nil {
			t.Fatal(err)
		}
	}
	// Related runs both ways, so one kept on b is unlinked too.
	if err := tr.Link(ctx, b.Key, a.Key, tracker.LinkRelates); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		for _, kind := range []tracker.LinkKind{tracker.LinkBlocks, tracker.LinkRelates} {
			if err := tr.Unlink(ctx, a.Key, b.Key, kind); err != nil {
				t.Fatalf("Unlink %s: %v", kind, err)
			}
		}
	}
	ta, _ := tr.read(a.Key)
	tb, _ := tr.read(b.Key)
	if len(tb.blockedBy) != 0 || len(ta.related) != 0 || len(tb.related) != 0 {
		t.Errorf("blocked_by %v, related %v and %v, want no links left", tb.blockedBy, ta.related, tb.related)
	}
	if err := tr.Unlink(ctx, a.Key, "T-99", tracker.LinkBlocks); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("Unlink to a missing ticket = %v, want ErrNotFound", err)
	}
}

// TestWritesAreReadBack swaps the file writer for one that reports success
// but writes nothing, standing in for a disk or an editor that loses it.
func TestWritesAreReadBack(t *testing.T) {
	tr, _ := open(t)
	ctx := context.Background()
	a := create(t, tr, "A", criteria, 0)
	b := create(t, tr, "B", criteria, 0)
	writes := map[string]func() error{
		"create": func() error {
			_, err := tr.Create(ctx, tracker.NewTicket{Status: "Todo", Title: "x"})
			return err
		},
		"move":    func() error { return tr.MoveTo(ctx, a.Key, "Done") },
		"comment": func() error { return tr.Comment(ctx, a.Key, "x") },
		"link":    func() error { return tr.Link(ctx, a.Key, b.Key, tracker.LinkBlocks) },
	}
	tr.write = func(string, []byte) error { return nil }
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			if err := write(); !errors.Is(err, tracker.ErrReadBack) && !errors.Is(err, tracker.ErrNotFound) {
				t.Errorf("err = %v, want a read-back failure", err)
			}
		})
	}
	boom := errors.New("disk full")
	tr.write = func(string, []byte) error { return boom }
	for name, write := range writes {
		t.Run(name+" write fails", func(t *testing.T) {
			if err := write(); !errors.Is(err, boom) {
				t.Errorf("err = %v, want the write error", err)
			}
		})
	}
}

func keys(ts []tracker.Ticket) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Key
	}
	return out
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
