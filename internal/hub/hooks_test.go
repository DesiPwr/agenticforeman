package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/testcmd"
)

// hook runs one hook with in as its JSON input and returns what it wrote,
// decoded, or nil when it wrote nothing (the CLI then goes ahead).
func hook(t *testing.T, s *Server, event, root, in string) map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := s.Hook(context.Background(), event, root, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Hook(%s): %v", event, err)
	}
	if out.Len() == 0 {
		return nil
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("Hook(%s) wrote %q, not JSON: %v", event, out.String(), err)
	}
	return got
}

func specific(out map[string]any) map[string]any {
	m, _ := out["hookSpecificOutput"].(map[string]any)
	return m
}

func (f fixture) eventsOf(t *testing.T, kind string) []store.Event {
	t.Helper()
	var out []store.Event
	for _, e := range f.events(t) {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// editor returns a func that runs the PreToolUse hook for one tool call
// editing path, with field naming the path in the tool's input.
func editor(t *testing.T, s *Server, root string) func(tool, field, path string) map[string]any {
	return func(tool, field, path string) map[string]any {
		in, _ := json.Marshal(map[string]any{"tool_name": tool, "cwd": root, "tool_input": map[string]string{field: path}})
		return hook(t, s, HookPreToolUse, root, string(in))
	}
}

func checkDeny(t *testing.T, what string, out map[string]any) {
	t.Helper()
	sp := specific(out)
	if sp["permissionDecision"] != "deny" || sp["hookEventName"] != "PreToolUse" {
		t.Errorf("%s = %v, want a PreToolUse deny", what, out)
	}
	reason, _ := sp["permissionDecisionReason"].(string)
	if !strings.Contains(reason, `"invoice-api"`) && !strings.Contains(reason, `"migrations"`) {
		t.Errorf("%s reason %q names no surface", what, reason)
	}
	if !strings.Contains(reason, "claim") {
		t.Errorf("%s reason %q does not say how to get a lease", what, reason)
	}
}

func TestPreToolUseBlocksAnEditInsideAnUnleasedSurface(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	edit := editor(t, f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1"), root)

	cases := []struct {
		tool, field, path string
		blocked           bool
	}{
		{"Edit", "file_path", filepath.Join(root, "api", "invoice.go"), true},
		{"Write", "file_path", "api/new.go", true}, // relative to cwd
		{"MultiEdit", "file_path", filepath.Join(root, "db", "001.sql"), true},
		{"NotebookEdit", "notebook_path", filepath.Join(root, "api", "n.ipynb"), true},
		{"Edit", "file_path", filepath.Join(root, "web", "page.go"), false}, // in no surface
		{"Edit", "file_path", filepath.Join(root, "apis.go"), false},        // "api/" is a directory
		{"Read", "file_path", filepath.Join(root, "api", "invoice.go"), false},
	}
	for _, c := range cases {
		out := edit(c.tool, c.field, c.path)
		switch {
		case c.blocked:
			checkDeny(t, c.tool+" "+c.path, out)
		case out != nil:
			t.Errorf("%s %s = %v, want it allowed", c.tool, c.path, out)
		}
	}
	if got := len(f.eventsOf(t, EventEditBlocked)); got != 4 {
		t.Errorf("%d edit_blocked events, want 4", got)
	}
}

func TestPreToolUseAllowsAnEditUnderTheTicketsLease(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	edit := editor(t, f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1"), root)

	// A granted lease lets the edit through; another ticket's does not.
	other, err := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "invoice-api", TicketKey: "DEV-2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetLeaseState(ctx, f.run.ID, other.ID, store.LeaseGranted, ""); err != nil {
		t.Fatal(err)
	}
	if out := edit("Edit", "file_path", filepath.Join(root, "api", "invoice.go")); specific(out)["permissionDecision"] != "deny" {
		t.Errorf("edit under another ticket's lease = %v, want deny", out)
	}
	mine, _ := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "invoice-api", TicketKey: "DEV-1"})
	if err := f.st.SetLeaseState(ctx, f.run.ID, mine.ID, store.LeaseGranted, ""); err != nil {
		t.Fatal(err)
	}
	if out := edit("Edit", "file_path", filepath.Join(root, "api", "invoice.go")); out != nil {
		t.Errorf("edit under its own lease = %v, want it allowed", out)
	}
}

// a fix round on an open pull request starts with no lease, so it
// may edit what its ticket produces; its push leases what it touched. A
// surface it does not produce still needs a claim, and a first build still
// needs its lease.
func TestPreToolUseLetsAFixRoundEditTheSurfacesItsTicketProduces(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	edit := editor(t, f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1"), root)
	if err := f.st.LinkTicketSurface(ctx, store.TicketSurface{RunID: f.run.ID, TicketKey: "DEV-1", Surface: "invoice-api", Relation: store.RelProduces}); err != nil {
		t.Fatal(err)
	}
	other, _ := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "invoice-api", TicketKey: "DEV-2"})
	if err := f.st.SetLeaseState(ctx, f.run.ID, other.ID, store.LeaseGranted, ""); err != nil {
		t.Fatal(err)
	}
	api := filepath.Join(root, "api", "invoice.go")

	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-1", State: "building"}); err != nil {
		t.Fatal(err)
	}
	checkDeny(t, "a first build's edit with no lease", edit("Edit", "file_path", api))

	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-1", State: "building", PR: 5}); err != nil {
		t.Fatal(err)
	}
	if out := edit("Edit", "file_path", api); out != nil {
		t.Errorf("a fix round's edit of a surface its ticket produces = %v, want it allowed", out)
	}
	checkDeny(t, "a fix round's edit of a surface its ticket does not produce", edit("Edit", "file_path", filepath.Join(root, "db", "001.sql")))
}

// QA's tools let it start any command with the test command's prefix; the
// hook holds the rest to the template, so no flag of go test writes a file.
func TestPreToolUseHoldsQAsTestCommandToItsTemplate(t *testing.T) {
	f := newFixture(t)
	tmpl, err := testcmd.Parse("go test -run {test} {package}")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	run := func(s *Server, cmd string) map[string]any {
		in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": root, "tool_input": map[string]string{"command": cmd}})
		return hook(t, s, HookPreToolUse, root, string(in))
	}
	qa := f.server(t, RoleQA, "qa-DEV-1", "DEV-1").WithTestCommand(tmpl)
	cases := []struct {
		cmd     string
		blocked bool
	}{
		{"go test -run TestX ./internal/x", false},
		{"go test -run '^TestX$' ./internal/x", false},
		{"go test -run TestX -o /tmp/x ./internal/x", true},
		{"go test -run TestX ./internal/x -coverprofile=c.out", true},
		{"go test -run TestX ./internal/x && rm -rf x", true},
		{"make test", false}, // not the test command; QA's tools decide
	}
	for _, c := range cases {
		out := run(qa, c.cmd)
		denied := specific(out)["permissionDecision"] == "deny"
		if denied != c.blocked {
			t.Errorf("QA running %q: out = %v, want blocked %v", c.cmd, out, c.blocked)
		}
		if reason, _ := specific(out)["permissionDecisionReason"].(string); denied && !strings.Contains(reason, "go test -run <test> <package>") {
			t.Errorf("reason %q does not show the command QA may run", reason)
		}
	}
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1").WithTestCommand(tmpl)
	if out := run(builder, "go test -run TestX -count=1 ./internal/x"); out != nil {
		t.Errorf("builder's go test = %v, want it left to the builder's tools", out)
	}
	if out := run(f.server(t, RoleQA, "qa-DEV-2", "DEV-2"), "go test -run TestX -o x ./a"); out != nil {
		t.Errorf("QA with no test command = %v, want it left to QA's tools", out)
	}
}

// QA's hook refuses a shell command its turn was not granted, with afm's
// text naming what QA may run, rather than leaving it to Claude Code's
// dontAsk refusal; a granted one it leaves to QA's tools.
func TestPreToolUseRefusesQAACommandItWasNotGranted(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	run := func(s *Server, cmd string) map[string]any {
		in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": root, "tool_input": map[string]string{"command": cmd}})
		return hook(t, s, HookPreToolUse, root, string(in))
	}
	granted := []string{"git diff *", "make test", "make test *", "cd web && npm test"}
	qa := f.server(t, RoleQA, "qa-DEV-1", "DEV-1").WithGranted(granted)
	cases := []struct {
		cmd     string
		refused bool
	}{
		{"make test", false},
		{"make test ./internal/x", false},
		{"git diff origin/main...HEAD", false},
		{"git diff a && git diff b", false},
		{"cd web && npm test", false}, // a granted check that is itself a chain
		{"git -C /elsewhere status", true},
		{"rm -rf x", true},
		{"make test && rm -rf x", true},
	}
	for _, c := range cases {
		out := run(qa, c.cmd)
		reason, _ := specific(out)["permissionDecisionReason"].(string)
		refused := specific(out)["permissionDecision"] == "deny"
		if refused != c.refused || (!refused && out != nil) {
			t.Errorf("QA running %q: out = %v, want refused %v and otherwise nothing", c.cmd, out, c.refused)
		}
		if refused && (!strings.HasPrefix(reason, "afm refused this command: "+c.cmd) || !strings.Contains(reason, "QA may only run git diff *, make test")) {
			t.Errorf("reason %q is not afm's refusal naming the command and what QA may run", reason)
		}
	}
	if out := run(f.server(t, RoleQA, "qa-DEV-2", "DEV-2"), "rm -rf x"); out != nil {
		t.Errorf("QA with no grants passed on = %v, want it left to QA's tools", out)
	}
	if out := run(f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1").WithGranted(granted), "rm -rf x"); out != nil {
		t.Errorf("builder's command = %v, want it left to the builder's tools", out)
	}
}

func TestPreToolUseFailsClosedForAnEdit(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	_ = f.st.Close() // every lookup now fails
	root := t.TempDir()
	in := `{"tool_name":"Edit","tool_input":{"file_path":"` + filepath.Join(root, "x.go") + `"}}`
	if out := hook(t, builder, HookPreToolUse, root, in); specific(out)["permissionDecision"] != "deny" {
		t.Errorf("edit with a broken store = %v, want deny", out)
	}
}

func TestMatchPath(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"api/", "api/x.go", true},
		{"api/", "api/v1/x.go", true},
		{"api/", "apis/x.go", false},
		{"services/billing/api/**", "services/billing/api/v1/h.go", true},
		{"services/billing/api/**", "services/billing/x.go", false},
		{"shared/types/invoice.go", "shared/types/invoice.go", true},
		{"shared/types/invoice.go", "shared/types/other.go", false},
		{"**/migrations/**", "migrations/001.sql", true},
		{"**/migrations/**", "a/b/migrations/001.sql", true},
		{"**/migrations/**", "a/b/migration/001.sql", false},
		{"*.sql", "x.sql", true},
		{"*.sql", "a/x.sql", false},
	}
	for _, c := range cases {
		if got := matchPath(c.pattern, c.path); got != c.want {
			t.Errorf("matchPath(%q, %q) = %v, want %v", c.pattern, c.path, got, c.want)
		}
	}
}

func TestPostToolUseDeliversUnreadMessagesOnce(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	root := t.TempDir()
	const in = `{"tool_name":"Bash","tool_input":{"command":"go test"}}`

	if out := hook(t, builder, HookPostToolUse, root, in); out != nil {
		t.Errorf("PostToolUse with no mail = %v, want nothing", out)
	}
	call(t, architect, "send", `{"to":"builder-DEV-1","body":"stop and use v2","kind":"blocking"}`)
	call(t, architect, "send", `{"to":"builder","body":"lunch at noon"}`)

	out := hook(t, builder, HookPostToolUse, root, in)
	sp := specific(out)
	ctxText, _ := sp["additionalContext"].(string)
	if sp["hookEventName"] != "PostToolUse" {
		t.Errorf("PostToolUse wrote %v, want PostToolUse output", out)
	}
	for _, want := range []string{"stop and use v2", "lunch at noon", "architect", "ack"} {
		if !strings.Contains(ctxText, want) {
			t.Errorf("additionalContext %q, want it to contain %q", ctxText, want)
		}
	}
	if again := hook(t, builder, HookPostToolUse, root, in); again != nil {
		t.Errorf("second PostToolUse = %v, want nothing: each message is delivered once", again)
	}

	// The injected text is not in stream-json, so each delivery is logged.
	ev := f.eventsOf(t, EventDelivered)
	if len(ev) != 1 || ev[0].Subject != "builder-DEV-1" || !strings.Contains(ev[0].Body, "stop and use v2") {
		t.Fatalf("delivered events = %+v, want one naming the agent and holding the text", ev)
	}

	// Delivery is not handling: the blocking message stays open, the info one
	// is read.
	open, err := builder.OpenBlocking(context.Background())
	if err != nil || len(open) != 1 || open[0].Body != "stop and use v2" {
		t.Errorf("OpenBlocking = %+v, %v; want the blocking message still open", open, err)
	}
	if got := call(t, builder, "inbox", `{}`); strings.Contains(got, "lunch") || !strings.Contains(got, "stop and use v2") {
		t.Errorf("inbox = %s, want only the blocking message", got)
	}
}

func TestStopBlocksWhileABlockingMessageIsOpen(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	architect := f.server(t, RoleArchitect, "architect", "")
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	root := t.TempDir()
	const in = `{"stop_hook_active":false}`

	if out := hook(t, builder, HookStop, root, in); out != nil {
		t.Errorf("Stop with nothing open = %v, want it allowed", out)
	}
	sent := call(t, architect, "send", `{"to":"builder-DEV-1","body":"rename the field","kind":"blocking"}`)
	call(t, architect, "send", `{"to":"builder-DEV-1","body":"just so you know"}`)

	for i := range MaxStopBlocks {
		out := hook(t, builder, HookStop, root, `{"stop_hook_active":true}`)
		reason, _ := out["reason"].(string)
		if out["decision"] != "block" || !strings.Contains(reason, "rename the field") {
			t.Fatalf("Stop %d = %v, want a block carrying the message", i+1, out)
		}
		if strings.Contains(reason, "just so you know") {
			t.Errorf("Stop reason %q carries an info message", reason)
		}
	}
	// The fourth stop in a row is let through, and the giving up is recorded
	// with the message, for the conductor to stall the ticket.
	if out := hook(t, builder, HookStop, root, `{"stop_hook_active":true}`); out != nil {
		t.Fatalf("Stop after %d blocks = %v, want it allowed", MaxStopBlocks, out)
	}
	gave := f.eventsOf(t, EventStopGaveUp)
	if len(gave) != 1 || !strings.Contains(gave[0].Body, "rename the field") {
		t.Fatalf("stop_gave_up events = %+v, want one with the message", gave)
	}
	msg, ok, err := builder.GaveUp(ctx, 0)
	if err != nil || !ok || !strings.Contains(msg, "rename the field") {
		t.Errorf("GaveUp = %q, %v, %v; want the message", msg, ok, err)
	}
	if _, ok, _ := builder.GaveUp(ctx, gave[0].ID); ok {
		t.Error("GaveUp after the event = true, want false")
	}
	if len(f.eventsOf(t, EventStopBlocked)) != MaxStopBlocks {
		t.Errorf("stop_blocked events = %d, want %d", len(f.eventsOf(t, EventStopBlocked)), MaxStopBlocks)
	}

	// Acknowledging through the hub is what handles it.
	var s sentMessage
	_ = json.Unmarshal([]byte(sent), &s)
	call(t, builder, "ack", `{"message":`+itoa(s.ID)+`}`)
	if out := hook(t, builder, HookStop, root, in); out != nil {
		t.Errorf("Stop after ack = %v, want it allowed", out)
	}
}

func TestStopStreakResetsOnceTheAgentMayStop(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	root := t.TempDir()

	ack := func(sent string) {
		var s sentMessage
		_ = json.Unmarshal([]byte(sent), &s)
		call(t, builder, "ack", `{"message":`+itoa(s.ID)+`}`)
	}
	first := call(t, architect, "send", `{"to":"builder-DEV-1","body":"one","kind":"blocking"}`)
	for range MaxStopBlocks - 1 {
		hook(t, builder, HookStop, root, `{}`)
	}
	ack(first)
	hook(t, builder, HookStop, root, `{}`) // allowed: the streak ends here

	call(t, architect, "send", `{"to":"builder-DEV-1","body":"two","kind":"blocking"}`)
	for i := range MaxStopBlocks {
		if out := hook(t, builder, HookStop, root, `{}`); out["decision"] != "block" {
			t.Fatalf("Stop %d on a new message = %v, want a block: the count starts again", i+1, out)
		}
	}
}

// Each agent's streak is its own: another agent being held or let stop in
// between neither adds to it nor resets it.
func TestStopStreakIgnoresOtherAgents(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	other := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2")
	root := t.TempDir()

	call(t, architect, "send", `{"to":"builder-DEV-1","body":"one","kind":"blocking"}`)
	sent := call(t, architect, "send", `{"to":"builder-DEV-2","body":"two","kind":"blocking"}`)
	for i := range MaxStopBlocks {
		hook(t, other, HookStop, root, `{}`)
		if out := hook(t, builder, HookStop, root, `{}`); out["decision"] != "block" {
			t.Fatalf("Stop %d = %v, want a block: the other agent's blocks are not this one's", i+1, out)
		}
	}
	var s sentMessage
	_ = json.Unmarshal([]byte(sent), &s)
	call(t, other, "ack", `{"message":`+itoa(s.ID)+`}`)
	hook(t, other, HookStop, root, `{}`) // the other agent may stop

	if out := hook(t, builder, HookStop, root, `{}`); out != nil {
		t.Fatalf("Stop after %d blocks = %v, want it let through: the other agent's stop does not reset this streak", MaxStopBlocks, out)
	}
	gave := f.eventsOf(t, EventStopGaveUp)
	if len(gave) != 1 || gave[0].Subject != "builder-DEV-1" {
		t.Errorf("stop_gave_up events = %+v, want one, for this agent", gave)
	}
}

func TestAck(t *testing.T) {
	f := newFixture(t)
	architect := f.server(t, RoleArchitect, "architect", "")
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	other := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2")

	sent := call(t, architect, "send", `{"to":"builder-DEV-1","body":"use v2","kind":"blocking"}`)
	var s sentMessage
	_ = json.Unmarshal([]byte(sent), &s)
	id := itoa(s.ID)

	callFails(t, builder, "ack", `{}`, "message")
	callFails(t, other, "ack", `{"message":`+id+`}`, "not an open message")
	call(t, builder, "ack", `{"message":`+id+`,"note":"switched to v2"}`)
	callFails(t, builder, "ack", `{"message":`+id+`}`, "not an open message")
	if got := call(t, builder, "inbox", `{}`); strings.Contains(got, "use v2") {
		t.Errorf("inbox after ack = %s, want the message gone", got)
	}
}

func TestHookRefusesUnknownEventsAndBadInput(t *testing.T) {
	f := newFixture(t)
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	var out bytes.Buffer
	if err := builder.Hook(context.Background(), "session-start", "", strings.NewReader(`{}`), &out); err == nil {
		t.Error("Hook(session-start) succeeded, want an error")
	}
	if err := builder.Hook(context.Background(), HookStop, "", strings.NewReader(`not json`), &out); err == nil {
		t.Error("Hook with bad input succeeded, want an error")
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// The CLI and the conductor can spell one directory two ways (on macOS /var is
// /private/var). The guard must see through that, or a leased surface is
// silently open.
func TestPreToolUseSeesThroughSymlinks(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ root, path string }{
		{root: link, path: filepath.Join(dir, "api", "invoice.go")},
		{root: dir, path: filepath.Join(link, "api", "invoice.go")},
		{root: link, path: filepath.Join(dir, "api", "brand", "new.go")}, // directories not made yet
	}
	for _, c := range cases {
		f := newFixture(t)
		edit := editor(t, f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1"), c.root)
		checkDeny(t, "Edit "+c.path+" under root "+c.root, edit("Edit", "file_path", c.path))
	}
}

// The reviewer may never write or run a shell command beyond reading git
// history, whatever a skill it invokes allows: a skill's allowed-tools
// cannot widen what this hook refuses.
func TestPreToolUseHoldsTheReviewerToReading(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	reviewer := f.server(t, RoleReviewer, "reviewer-DEV-1", "DEV-1")
	call := func(s *Server, tool string, input map[string]string) map[string]any {
		in, _ := json.Marshal(map[string]any{"tool_name": tool, "cwd": root, "tool_input": input})
		return hook(t, s, HookPreToolUse, root, string(in))
	}
	cases := []struct {
		tool    string
		input   map[string]string
		blocked bool
	}{
		{"Bash", map[string]string{"command": "git diff origin/main...HEAD"}, false},
		{"Bash", map[string]string{"command": "git log --oneline -5"}, false},
		{"Bash", map[string]string{"command": "git show HEAD:a.go"}, false},
		{"Read", map[string]string{"file_path": filepath.Join(root, "a.go")}, false},
		{"Skill", map[string]string{"skill": "rt:branch-review"}, false},
		{"mcp__pg__query", map[string]string{"sql": "explain select 1"}, false},
		{"Bash", map[string]string{"command": "go test -race ./..."}, true},
		{"Bash", map[string]string{"command": "git diff && rm -rf x"}, true},
		{"Bash", map[string]string{"command": "git diff > out.txt"}, true},
		{"Bash", map[string]string{"command": "git log $(rm x)"}, true},
		{"Bash", map[string]string{"command": "git diff --output=x"}, true},
		{"Bash", map[string]string{"command": `git diff "--output=x"`}, true},
		{"Bash", map[string]string{"command": "git log '--output=x'"}, true},
		{"Bash", map[string]string{"command": "git diff # x"}, false},
		{"Bash", map[string]string{"command": "git log --format='%h %s' -5 && git diff --stat"}, false},
		{"Bash", map[string]string{"command": "git log | head -5"}, true},
		{"Bash", map[string]string{"command": "git commit -m x"}, true},
		{"Write", map[string]string{"file_path": filepath.Join(root, "a.go")}, true},
		{"Edit", map[string]string{"file_path": filepath.Join(root, "a.go")}, true},
		{"MultiEdit", map[string]string{"file_path": filepath.Join(root, "a.go")}, true},
		{"NotebookEdit", map[string]string{"notebook_path": filepath.Join(root, "a.ipynb")}, true},
	}
	for _, c := range cases {
		out := call(reviewer, c.tool, c.input)
		if denied := specific(out)["permissionDecision"] == "deny"; denied != c.blocked {
			t.Errorf("reviewer %s %v: out = %v, want blocked %v", c.tool, c.input, out, c.blocked)
		}
	}
	// Other roles keep their own tools.
	if out := call(f.server(t, RoleQA, "qa-DEV-1", "DEV-1"), "Bash", map[string]string{"command": "make test"}); out != nil {
		t.Errorf("QA's make test = %v, want it left to QA's tools", out)
	}
}

// A pack's gate_tools grant the reviewer the commands its review skill
// needs, and nothing that writes, whatever the pattern's wildcard lets in.
func TestPreToolUseLetsTheReviewerRunItsGateCommands(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	other := t.TempDir()
	reviewer := f.server(t, RoleReviewer, "reviewer-DEV-1", "DEV-1").WithGateCommands([]string{"go test *", "git -C * pull --ff-only", "git fetch *", "go -C * test *"})
	cases := []struct {
		command string
		blocked bool
	}{
		{"go test -race ./...", false},
		{"go test", false},
		{"git fetch origin main", false},
		{"go test ./... 2>&1 && git fetch origin 2>/dev/null; git log --format='%h %s' -5", false},
		// A pipe leads only into a text command such as head.
		{"git diff --stat | git fetch origin", true},
		{"go test ./... | tee x", true},
		{"git diff | head -5", true},
		{"go test ./... && git push", true},
		{"echo $(cat secret)", true},
		{"git -C " + other + " pull --ff-only", false},
		{"git diff origin/main...HEAD", false},
		{"go vet ./...", true},
		{"go test ./... > out.txt", true},
		{"go test -coverprofile=c.out ./...", true},
		{"git -C " + root + " pull --ff-only", true},
		{"git -C x push --force pull --ff-only", true},
		{`git fetch "--upload-pack=git push -f origin HEAD:main #" .`, true},
		{"git fetch --upload-pack=x .", true},
		{"git -C " + other + " pull --ff-only --upload-pack=x", true},
		{"go -C tests/integration test -tags=integration ./...", false},
		{"go -C " + other + " test ./...", true},
		{"go -C tests/integration test -o x ./...", true},
	}
	for _, c := range cases {
		in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": root, "tool_input": map[string]string{"command": c.command}})
		out := hook(t, reviewer, HookPreToolUse, root, string(in))
		if denied := specific(out)["permissionDecision"] == "deny"; denied != c.blocked {
			t.Errorf("gated reviewer %q: out = %v, want blocked %v", c.command, out, c.blocked)
		}
	}
}

// A chained gate command whose every part gate_tools grant is allowed by
// the hook itself, so Claude Code's own allow-rule matching, which may not
// split a chain, cannot refuse it; one with a refused part is denied.
func TestPreToolUseAllowsAChainOfGrantedGateCommands(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	reviewer := f.server(t, RoleReviewer, "reviewer-DEV-1", "DEV-1").WithGateCommands([]string{
		"git status *", "git fetch *", "git rev-parse *", "head *", "tail *", "wc *", "sort *", "grep *", "cat *"})
	cases := []struct{ command, want string }{
		// A gate command once refused though each part was granted.
		{"git status --porcelain | head; git fetch origin 2>&1 | tail -2; git rev-parse HEAD origin/main", "allow"},
		{"git status && git fetch origin || git rev-parse HEAD", "allow"},
		{"git log --oneline | grep fix | sort | wc -l", "allow"},
		{"git fetch origin 1>&2 2>/dev/null", "allow"},
		{"git status; git push", "deny"},
		{"git status | cat", "deny"},
		{"git status | sort -o out", "deny"},
		{"git status > out.txt", "deny"},
		{"git fetch origin 2> err.txt", "deny"},
		{"git status $(git rev-parse HEAD)", "deny"},
		{"git status `git rev-parse HEAD`", "deny"},
		{"git fetch origin &", "deny"},
	}
	for _, c := range cases {
		in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": root, "tool_input": map[string]string{"command": c.command}})
		out := hook(t, reviewer, HookPreToolUse, root, string(in))
		if got := specific(out)["permissionDecision"]; got != c.want {
			t.Errorf("gated reviewer %q: out = %v, want %s", c.command, out, c.want)
		}
	}
}
