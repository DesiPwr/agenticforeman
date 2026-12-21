package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEnsureTokenCreatesAPrivateFileOnceAndReusesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conf", "api.token")
	first, err := EnsureToken(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) < 32 {
		t.Fatalf("token %q is too short", first)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode = %v, want 0600", fi.Mode().Perm())
	}
	again, err := EnsureToken(path)
	if err != nil || again != first {
		t.Fatalf("second EnsureToken = %q, %v; want the first token", again, err)
	}
	read, err := ReadToken(path)
	if err != nil || read != first {
		t.Fatalf("ReadToken = %q, %v", read, err)
	}
}

func TestReadTokenRefusesAMissingOrEmptyOrOpenFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadToken(filepath.Join(dir, "none")); err == nil || !strings.Contains(err.Error(), "afm serve") {
		t.Fatalf("missing file: err = %v, want a hint to start afm serve", err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadToken(empty); err == nil {
		t.Fatal("empty file: want an error")
	}
	open := filepath.Join(dir, "open")
	if err := os.WriteFile(open, []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadToken(open); err == nil {
		t.Fatal("file others can read: want an error")
	}
}

func newTestClient(t *testing.T, b Backend, token string) *Client {
	t.Helper()
	ts := newTestServer(t, b)
	c, err := NewClient(ts.URL, token, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewClientNeedsAnAddressAndToken(t *testing.T) {
	if _, err := NewClient("", "t", nil); err == nil {
		t.Fatal("no address: want an error")
	}
	if _, err := NewClient("http://127.0.0.1:1", "", nil); err == nil {
		t.Fatal("no token: want an error")
	}
}

func TestClientCallsEachRoute(t *testing.T) {
	ctx := context.Background()
	b := &fakeBackend{}
	c := newTestClient(t, b, testToken)
	steps := []struct {
		name string
		do   func() error
		want string
	}{
		{"start", func() error { _, err := c.StartRun(ctx, validRun()); return err }, "start Epic"},
		{"plan", func() error { _, err := c.Plan(ctx, PlanOptions{Mode: PlanApprove, Project: "E"}); return err }, "plan approve E"},
		{"status", func() error { _, err := c.RunStatus(ctx, 4); return err }, "status 4"},
		{"stop", func() error { _, err := c.StopRun(ctx, Latest); return err }, "stop latest"},
		{"tickets", func() error { _, err := c.Tickets(ctx, 4); return err }, "tickets 4"},
		{"ticket", func() error { _, err := c.Ticket(ctx, 4, "DEV-2"); return err }, "ticket 4 DEV-2"},
		{"questions", func() error { _, err := c.Questions(ctx, Latest); return err }, "questions latest"},
		{"inbox", func() error { _, err := c.Inbox(ctx, Latest); return err }, "inbox latest"},
		{"approval", func() error { return c.RequestApproval(ctx, Latest, "DEV-2", "ann") }, "approval latest DEV-2 ann"},
		{"merge", func() error {
			_, err := c.Merge(ctx, 4, "DEV-2", MergeOptions{GitHubRepo: "o/r", Method: "merge"})
			return err
		}, "merge 4 DEV-2 o/r merge"},
		{"resume", func() error {
			_, err := c.Resume(ctx, 4, "DEV-2", ResumeOptions{Note: "go on", By: "ana", Confirm: true})
			return err
		}, "resume 4 DEV-2 ana go on true"},
		{"say", func() error { _, err := c.Say(ctx, Latest, "builder-1", SayOptions{Body: "hi there"}); return err }, "say latest builder-1 hi there false"},
		{"say queued", func() error {
			_, err := c.Say(ctx, 4, "builder-1", SayOptions{Body: "later", Queue: true})
			return err
		}, "say 4 builder-1 later true"},
		{"report", func() error { _, err := c.Report(ctx, 4); return err }, "report 4"},
		{"gc", func() error { _, err := c.GC(ctx, GCOptions{DryRun: true, Repo: "/r"}); return err }, "gc true /r"},
		{"resources", func() error {
			s, err := c.Resources(ctx, 4)
			if err == nil && (len(s.Tickets) != 1 || s.Tickets[0].MemoryBytes != 2048) {
				err = fmt.Errorf("sample %+v", s)
			}
			return err
		}, "resources 4"},
		{"run resources", func() error {
			r, err := c.RunResources(ctx, Latest)
			if err == nil && (r.Samples != 2 || r.Tickets[0].PeakMemory != 4096) {
				err = fmt.Errorf("run resources %+v", r)
			}
			return err
		}, "run resources latest"},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if got := b.lastCall(); got != s.want {
			t.Fatalf("%s: backend call = %q, want %q", s.name, got, s.want)
		}
	}
}

func TestClientDecodesAnswers(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t, &fakeBackend{}, testToken)
	st, err := c.RunStatus(ctx, Latest)
	if err != nil || st.Text != "the table" {
		t.Fatalf("RunStatus = %+v, %v", st, err)
	}
	qs, err := c.Questions(ctx, Latest)
	if err != nil || len(qs) != 1 || qs[0].Body != "which?" {
		t.Fatalf("Questions = %+v, %v", qs, err)
	}
	res, err := c.GC(ctx, GCOptions{DryRun: true})
	if err != nil || !res.DryRun || len(res.Removed) != 1 {
		t.Fatalf("GC = %+v, %v", res, err)
	}
}

func TestClientReturnsTheServersError(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t, &fakeBackend{err: errors.New("disk on fire")}, testToken)
	_, err := c.RunStatus(ctx, Latest)
	if err == nil || !strings.Contains(err.Error(), "disk on fire") {
		t.Fatalf("err = %v, want the server's message", err)
	}
	bad := newTestClient(t, &fakeBackend{}, "wrong")
	if _, err := bad.RunStatus(ctx, Latest); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("wrong token: err = %v", err)
	}
}

func TestClientSaysWhenNoServerAnswers(t *testing.T) {
	c, err := NewClient("http://127.0.0.1:1", "t", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.RunStatus(context.Background(), Latest)
	if err == nil || !strings.Contains(err.Error(), "afm serve") {
		t.Fatalf("err = %v, want a hint to start afm serve", err)
	}
}

func TestClientWatchFollowsTheStream(t *testing.T) {
	b := &fakeBackend{}
	b.addEvent(Event{ID: 1, Kind: "a"})
	c := newTestClient(t, b, testToken)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var got []Event
	err := c.Watch(ctx, Latest, 0, func(e Event) error {
		got = append(got, e)
		if e.ID == 1 {
			b.addEvent(Event{ID: 2, Kind: "b", Body: "live"})
		}
		if e.ID == 2 {
			cancel()
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	if len(got) != 2 || got[1].Body != "live" {
		t.Fatalf("events = %+v", got)
	}
}

func TestClientWatchStopsOnTheCallbacksError(t *testing.T) {
	b := &fakeBackend{}
	b.addEvent(Event{ID: 1, Kind: "a"})
	c := newTestClient(t, b, testToken)
	stop := errors.New("enough")
	err := c.Watch(context.Background(), 4, 0, func(Event) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatalf("Watch = %v, want the callback's error", err)
	}
}

func TestClientWatchReportsARefusal(t *testing.T) {
	c := newTestClient(t, &fakeBackend{err: ErrNotFound}, testToken)
	err := c.Watch(context.Background(), 9, 0, func(Event) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("Watch = %v, want the server's not found", err)
	}
}
