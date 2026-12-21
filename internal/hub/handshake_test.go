package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestDiffLines(t *testing.T) {
	cases := []struct {
		name, a, b, want string
	}{
		{"same", "x\ny\n", "x\ny\n", "  x\n  y\n"},
		{"added", "x\n", "x\ny\n", "  x\n+ y\n"},
		{"removed", "x\ny\n", "y\n", "- x\n  y\n"},
		{"changed", "id int\nname string\n", "id int\nname string\nemail string\n", "  id int\n  name string\n+ email string\n"},
		{"replaced", "a\nb\nc\n", "a\nB\nc\n", "  a\n- b\n+ B\n  c\n"},
		{"from nothing", "", "a\n", "+ a\n"},
		{"no final newline", "a", "a\nb", "  a\n+ b\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := diffLines(c.a, c.b); got != c.want {
				t.Errorf("diffLines(%q, %q) =\n%s\nwant\n%s", c.a, c.b, got, c.want)
			}
		})
	}
}

func (f fixture) link(t *testing.T, ticket, surface, rel string) {
	t.Helper()
	if err := f.st.LinkTicketSurface(context.Background(), store.TicketSurface{RunID: f.run.ID, TicketKey: ticket, Surface: surface, Relation: rel}); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) pauses(t *testing.T, ticket string) []store.Pause {
	t.Helper()
	ps, err := f.st.OpenPauses(context.Background(), f.run.ID, ticket)
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

// toolCall runs the PreToolUse hook for one call of tool.
func toolCall(t *testing.T, s *Server, root, tool string) map[string]any {
	in, _ := json.Marshal(map[string]any{"tool_name": tool, "cwd": root, "tool_input": map[string]string{"command": "go test ./..."}})
	return hook(t, s, HookPreToolUse, root, string(in))
}

// frozenV2 sets up invoice-api with producer DEV-1 and consumers DEV-2 and
// DEV-3 (DEV-4 consumes another surface), freezes v1 and then v2, which
// adds a field, and returns contract_freeze's answer for v2.
func (f fixture) frozenV2(t *testing.T) string {
	t.Helper()
	architect := f.server(t, RoleArchitect, "architect", "")
	producer := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	f.link(t, "DEV-1", "invoice-api", store.RelProduces)
	f.link(t, "DEV-2", "invoice-api", store.RelConsumes)
	f.link(t, "DEV-3", "invoice-api", store.RelConsumes)
	f.link(t, "DEV-4", "migrations", store.RelConsumes)

	call(t, producer, "contract_propose", `{"surface":"invoice-api","text":"GET /invoices\nid int\n"}`)
	call(t, architect, "contract_freeze", `{"surface":"invoice-api","version":1}`)
	if ps := f.pauses(t, "DEV-2"); len(ps) != 0 {
		t.Fatalf("v1 paused DEV-2 with %+v, want nothing: there was nothing to change from", ps)
	}

	call(t, producer, "contract_propose", `{"surface":"invoice-api","text":"GET /invoices\nid int\ntotal int\n"}`)
	if ps := f.pauses(t, "DEV-2"); len(ps) != 0 {
		t.Fatalf("a proposal paused DEV-2 with %+v, want nothing until it is frozen", ps)
	}
	return call(t, architect, "contract_freeze", `{"surface":"invoice-api","version":2}`)
}

func TestAV2ContractPausesEveryConsumerWithTheDiff(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	got := f.frozenV2(t)
	if !strings.Contains(got, `"paused":["DEV-2","DEV-3"]`) {
		t.Errorf("contract_freeze v2 = %s, want it to name the paused consumers", got)
	}
	for _, ticket := range []string{"DEV-2", "DEV-3"} {
		ps := f.pauses(t, ticket)
		if len(ps) != 1 || ps[0].FromVersion != 1 || ps[0].ToVersion != 2 {
			t.Fatalf("%s pauses = %+v, want one from v1 to v2", ticket, ps)
		}
		if !strings.Contains(ps[0].Body, "+ total int") || !strings.Contains(ps[0].Body, "  id int") {
			t.Errorf("%s pause message %q does not carry the v1-to-v2 difference", ticket, ps[0].Body)
		}
	}
	for _, ticket := range []string{"DEV-1", "DEV-4"} {
		if ps := f.pauses(t, ticket); len(ps) != 0 {
			t.Errorf("%s paused with %+v, want only the surface's consumers", ticket, ps)
		}
	}
	// Freezing v2 again changes nothing, so it pauses no one twice.
	call(t, architect, "contract_freeze", `{"surface":"invoice-api","version":2}`)
	if ps := f.pauses(t, "DEV-2"); len(ps) != 1 {
		t.Errorf("DEV-2 has %d pauses after a repeated freeze, want 1", len(ps))
	}
}

// breakPausesOf makes recording a pause for ticket fail, with a trigger on a
// second connection to the fixture's database, and returns what removes it.
func (f fixture) breakPausesOf(t *testing.T, ticket string) func() {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+f.path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(context.Background(), `CREATE TRIGGER break_pause BEFORE INSERT ON contract_pauses
		WHEN NEW.ticket_key = '`+ticket+`' BEGIN SELECT RAISE(ABORT, 'pause broken on purpose'); END`); err != nil {
		t.Fatal(err)
	}
	return func() {
		if _, err := db.ExecContext(context.Background(), `DROP TRIGGER break_pause`); err != nil {
			t.Fatal(err)
		}
	}
}

// A freeze whose pauses fail partway leaves the old version frozen and no
// consumer paused, so a retry freezes it and pauses every consumer.
func TestAFreezeWhosePausesFailPartwayChangesNothingAndARetryPausesAll(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	producer := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	f.link(t, "DEV-1", "invoice-api", store.RelProduces)
	f.link(t, "DEV-2", "invoice-api", store.RelConsumes)
	f.link(t, "DEV-3", "invoice-api", store.RelConsumes)
	call(t, producer, "contract_propose", `{"surface":"invoice-api","text":"GET /invoices\nid int\n"}`)
	call(t, architect, "contract_freeze", `{"surface":"invoice-api","version":1}`)
	call(t, producer, "contract_propose", `{"surface":"invoice-api","text":"GET /invoices\nid int\ntotal int\n"}`)

	// DEV-2 is paused first, then DEV-3 fails.
	repair := f.breakPausesOf(t, "DEV-3")
	callFails(t, architect, "contract_freeze", `{"surface":"invoice-api","version":2}`, "pause broken on purpose")
	cv, err := f.st.FrozenContract(context.Background(), f.run.ID, "invoice-api")
	if err != nil {
		t.Fatal(err)
	}
	if cv.Version != 1 {
		t.Errorf("frozen version after a failed freeze = v%d, want v1 still", cv.Version)
	}
	for _, ticket := range []string{"DEV-2", "DEV-3"} {
		if ps := f.pauses(t, ticket); len(ps) != 0 {
			t.Errorf("%s paused with %+v by a failed freeze, want nothing", ticket, ps)
		}
	}

	repair()
	got := call(t, architect, "contract_freeze", `{"surface":"invoice-api","version":2}`)
	if !strings.Contains(got, `"paused":["DEV-2","DEV-3"]`) {
		t.Errorf("retried contract_freeze v2 = %s, want it to pause both consumers", got)
	}
	for _, ticket := range []string{"DEV-2", "DEV-3"} {
		if ps := f.pauses(t, ticket); len(ps) != 1 || ps[0].FromVersion != 1 || ps[0].ToVersion != 2 {
			t.Errorf("%s pauses after the retry = %+v, want one from v1 to v2", ticket, ps)
		}
	}
}

// Older code froze v2 and then paused consumers one by one, so a failure
// could leave v2 frozen with DEV-3 never paused. Freezing v2 again pauses
// DEV-3 with the v1-to-v2 difference, and leaves DEV-2's pause alone.
func TestFreezingAHalfPausedVersionAgainPausesTheRest(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	architect := f.server(t, RoleArchitect, "architect", "")
	producer := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	f.link(t, "DEV-1", "invoice-api", store.RelProduces)
	f.link(t, "DEV-2", "invoice-api", store.RelConsumes)
	f.link(t, "DEV-3", "invoice-api", store.RelConsumes)
	call(t, producer, "contract_propose", `{"surface":"invoice-api","text":"GET /invoices\nid int\n"}`)
	call(t, architect, "contract_freeze", `{"surface":"invoice-api","version":1}`)
	call(t, producer, "contract_propose", `{"surface":"invoice-api","text":"GET /invoices\nid int\ntotal int\n"}`)
	// What the old code left behind.
	if err := f.st.FreezeContract(ctx, f.run.ID, "invoice-api", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SendPause(ctx,
		store.Pause{RunID: f.run.ID, TicketKey: "DEV-2", Surface: "invoice-api", FromVersion: 1, ToVersion: 2},
		store.Message{RunID: f.run.ID, From: "architect", To: BuilderName("DEV-2"), Kind: store.KindBlocking, Body: "changed"}); err != nil {
		t.Fatal(err)
	}

	got := call(t, architect, "contract_freeze", `{"surface":"invoice-api","version":2}`)
	if !strings.Contains(got, `"paused":["DEV-3"]`) {
		t.Errorf("contract_freeze v2 again = %s, want it to pause DEV-3 only", got)
	}
	if ps := f.pauses(t, "DEV-2"); len(ps) != 1 || ps[0].Body != "changed" {
		t.Errorf("DEV-2 pauses = %+v, want its first one only", ps)
	}
	ps := f.pauses(t, "DEV-3")
	if len(ps) != 1 || ps[0].FromVersion != 1 || ps[0].ToVersion != 2 || !strings.Contains(ps[0].Body, "+ total int") {
		t.Errorf("DEV-3 pauses = %+v, want one from v1 to v2 with the difference", ps)
	}
}

// A contract change pauses a ticket's builder, not its review gate's
// reviewer: the reviewer runs under the hub's hooks but may not
// call ack, so a pause would refuse every call it makes until the gate's cap.
func TestAPausedTicketsReviewerIsNotHeld(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	reviewer := f.server(t, RoleReviewer, "reviewer-DEV-2", "DEV-2")
	f.frozenV2(t)
	if len(f.pauses(t, "DEV-2")) == 0 {
		t.Fatal("DEV-2 is not paused; the test needs it paused")
	}
	if out := toolCall(t, reviewer, root, "Read"); out != nil {
		t.Errorf("reviewer's Read on a paused ticket = %v, want it allowed", out)
	}
}

// The consumer is stopped at its next tool call, whatever the tool, and is
// told the difference. Hub tools still work, so it can read v2 and
// acknowledge, which lets it carry on.
func TestAPausedConsumerIsHeldAtItsNextToolCall(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	producer := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	consumer := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2")
	f.frozenV2(t)
	for _, tool := range []string{"Bash", "Read", "Edit"} {
		out := toolCall(t, consumer, root, tool)
		reason, _ := specific(out)["permissionDecisionReason"].(string)
		if specific(out)["permissionDecision"] != "deny" || !strings.Contains(reason, "+ total int") || !strings.Contains(reason, "ack") {
			t.Errorf("%s while paused = %v, want a deny carrying the diff and how to resume", tool, out)
		}
	}
	if out := toolCall(t, consumer, root, "mcp__afm__contract_get"); out != nil {
		t.Errorf("hub tool while paused = %v, want it allowed", out)
	}
	if out := toolCall(t, producer, root, "Bash"); out != nil {
		t.Errorf("producer's tool call = %v, want it allowed", out)
	}
	if n := len(f.eventsOf(t, EventPaused)); n != 3 {
		t.Errorf("%d %s events, want one per denied call", n, EventPaused)
	}

	id := itoa(f.pauses(t, "DEV-2")[0].MessageID)
	call(t, consumer, "ack", `{"message":`+id+`,"note":"added total"}`)
	if out := toolCall(t, consumer, root, "Bash"); out != nil {
		t.Errorf("tool call after the ack = %v, want it allowed", out)
	}
}

func TestPausedConsumerIsDeniedWhenThePauseCannotBeChecked(t *testing.T) {
	f := newFixture(t)
	consumer := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2")
	_ = f.st.Close()
	if out := toolCall(t, consumer, t.TempDir(), "Bash"); specific(out)["permissionDecision"] != "deny" {
		t.Errorf("tool call with a broken store = %v, want deny: a contract change must not slip past", out)
	}
}

func TestGrantKeepsOneHolderOnADesignCoupledSurface(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.st.SaveSurface(ctx, store.Surface{RunID: f.run.ID, Name: "router", Paths: []string{"router.go"}, Additive: true}); err != nil {
		t.Fatal(err)
	}
	architect := f.server(t, RoleArchitect, "architect", "")
	one := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	two := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2")

	call(t, one, "claim", `{"surface":"invoice-api"}`) // 1
	call(t, two, "claim", `{"surface":"invoice-api"}`) // 2
	call(t, one, "claim", `{"surface":"router"}`)      // 3
	call(t, two, "claim", `{"surface":"router"}`)      // 4
	call(t, architect, "grant", `{"request":1,"yes":true}`)
	call(t, architect, "grant", `{"request":2,"yes":false,"reason":"split the work"}`)
	call(t, architect, "grant", `{"request":3,"yes":true}`)
	call(t, architect, "grant", `{"request":4,"yes":true}`) // additive: several holders

	// Once the holder releases, the surface can be granted again.
	call(t, two, "claim", `{"surface":"invoice-api"}`) // 5
	call(t, one, "release", `{"surface":"invoice-api"}`)
	call(t, architect, "grant", `{"request":5,"yes":true}`)
}

// A grant that only the one-holder rule stops keeps the claim waiting for
// the holder; one that would close a cycle of waits is
// refused, since neither ticket would ever be granted.
func TestGrantOnASurfaceAnotherTicketHoldsWaitsForIt(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.st.SaveSurface(ctx, store.Surface{RunID: f.run.ID, Name: "app.commands", Paths: []string{"cmd/"}}); err != nil {
		t.Fatal(err)
	}
	architect := f.server(t, RoleArchitect, "architect", "")
	one := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	two := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2")

	call(t, one, "claim", `{"surface":"invoice-api"}`) // 1
	call(t, architect, "grant", `{"request":1,"yes":true}`)
	call(t, two, "claim", `{"surface":"invoice-api"}`) // 2
	out := call(t, architect, "grant", `{"request":2,"yes":true,"reason":"fine once DEV-1 is done"}`)
	if !strings.Contains(out, `"state":"waiting"`) || !strings.Contains(out, `"holder":"DEV-1"`) {
		t.Errorf("grant = %s, want the claim waiting for DEV-1", out)
	}
	waits, err := f.st.WaitingLeases(ctx, f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(waits) != 1 || waits[0].Request != 2 || waits[0].Holder != "DEV-1" || waits[0].Reason != "fine once DEV-1 is done" {
		t.Errorf("waits = %+v, want request 2 waiting for DEV-1", waits)
	}

	// DEV-2 holds app.commands and waits for DEV-1, so DEV-1 waiting for
	// DEV-2 would be a deadlock.
	call(t, two, "claim", `{"surface":"app.commands"}`) // 3
	call(t, architect, "grant", `{"request":3,"yes":true}`)
	call(t, one, "claim", `{"surface":"app.commands"}`) // 4
	callFails(t, architect, "grant", `{"request":4,"yes":true}`, "waits for a surface DEV-1 holds")
}

// The DB agent's grants carry a migration id, given at the grant, so its
// claims never wait.
func TestDBGrantOnAHeldSurfaceIsRefusedAsBefore(t *testing.T) {
	f := newFixture(t)
	db := f.server(t, RoleDB, "db", "")
	one := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	two := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2")
	call(t, one, "claim", `{"surface":"migrations"}`) // 1
	call(t, db, "grant", `{"request":1,"yes":true,"migration":"0007"}`)
	call(t, two, "claim", `{"surface":"migrations"}`) // 2
	callFails(t, db, "grant", `{"request":2,"yes":true,"migration":"0008"}`, "DEV-1")
}

func TestAnAllowedEditKeepsItsLeaseAlive(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	l, _ := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "invoice-api", TicketKey: "DEV-1"})
	if err := f.st.SetLeaseState(ctx, f.run.ID, l.ID, store.LeaseGranted, ""); err != nil {
		t.Fatal(err)
	}
	// Puts the grant before the cutoff, so the lease would expire but for
	// the edit. It cannot race: a short sleep leaves the grant at the
	// cutoff, which only lets the test pass without proving the touch.
	time.Sleep(5 * time.Millisecond)
	before := time.Now()
	edit := editor(t, f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1"), root)
	if out := edit("Write", "file_path", filepath.Join(root, "api", "x.go")); out != nil {
		t.Fatalf("edit under its lease = %v, want it allowed", out)
	}
	expired, err := f.st.ExpireIdleLeases(ctx, f.run.ID, before)
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 0 {
		t.Errorf("expired %+v, want none: the edit touched the lease", expired)
	}
}

// A released lease ends the right to edit but still covers what was edited
// under it, so the push that follows is not refused.
func TestAReleasedLeaseBlocksNewEditsButCoversThePush(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	l, _ := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "invoice-api", TicketKey: "DEV-1"})
	if err := f.st.SetLeaseState(ctx, f.run.ID, l.ID, store.LeaseGranted, ""); err != nil {
		t.Fatal(err)
	}
	edit := editor(t, builder, root)
	if out := edit("Write", "file_path", filepath.Join(root, "api", "x.go")); out != nil {
		t.Fatalf("edit under its lease = %v, want it allowed", out)
	}
	call(t, builder, "release", `{"surface":"invoice-api"}`)
	if out := edit("Write", "file_path", filepath.Join(root, "api", "y.go")); out == nil {
		t.Error("edit after release allowed, want it denied")
	}
	got, err := UnleasedFiles(ctx, f.st, f.run.ID, "DEV-1", []string{"api/x.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("UnleasedFiles after release = %+v, want none", got)
	}
}

func TestUnleasedFiles(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	l, _ := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "invoice-api", TicketKey: "DEV-1"})
	if err := f.st.SetLeaseState(ctx, f.run.ID, l.ID, store.LeaseGranted, ""); err != nil {
		t.Fatal(err)
	}
	files := []string{"README.md", "api/invoice.go", "db/001.sql", "db/002.sql"}
	cases := []struct {
		ticket string
		want   []Violation
	}{
		{"DEV-1", []Violation{{Path: "db/001.sql", Surface: "migrations"}, {Path: "db/002.sql", Surface: "migrations"}}},
		{"DEV-2", []Violation{{Path: "api/invoice.go", Surface: "invoice-api"}, {Path: "db/001.sql", Surface: "migrations"}, {Path: "db/002.sql", Surface: "migrations"}}},
		{"", []Violation{{Path: "api/invoice.go", Surface: "invoice-api"}, {Path: "db/001.sql", Surface: "migrations"}, {Path: "db/002.sql", Surface: "migrations"}}},
	}
	for _, c := range cases {
		got, err := UnleasedFiles(ctx, f.st, f.run.ID, c.ticket, files)
		if err != nil {
			t.Fatalf("UnleasedFiles(%s): %v", c.ticket, err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("UnleasedFiles(%s) = %+v, want %+v", c.ticket, got, c.want)
		}
	}
	if got, _ := UnleasedFiles(ctx, f.st, f.run.ID, "DEV-2", []string{"README.md"}); len(got) != 0 {
		t.Errorf("files outside every surface = %+v, want no violations", got)
	}
}
