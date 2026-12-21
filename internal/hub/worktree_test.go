package hub

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// On a worker, the part of a hook that needs the worktree is done there:
// a builder's command is looked at before and after, and a look before a
// command the conductor refused is dropped, so it holds no later check.
func TestLocalFactsLookAtABuildersCommandAndDropLookDropsIt(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	dir := f.worktreeWithCheckLog(t)
	id := Identity{Role: RoleBuilder, Agent: "builder-DEV-1", Ticket: "DEV-1"}
	cmd := func(useID, line string) HookInput {
		var in HookInput
		in.ToolName, in.ToolUseID, in.ToolInput.Command = "Bash", useID, line
		return in
	}
	none := func(context.Context) ([]checkoutput.File, error) { return nil, nil }

	ran := cmd("t1", "touch new.txt")
	if got := LocalFacts(ctx, id, HookPreToolUse, dir, ran, none); got.Running != "" {
		t.Fatalf("before a command with no check running: %+v", got)
	}
	writeIn(t, dir, "new.txt", "new\n")
	if got := LocalFacts(ctx, id, HookPostToolUse, dir, ran, none); len(got.Wrote) != 1 || got.Wrote[0] != "new.txt" {
		t.Errorf("after the command: wrote %v; want new.txt", got.Wrote)
	}

	refused := cmd("t2", "touch other.txt")
	LocalFacts(ctx, id, HookPreToolUse, dir, refused, none)
	DropLook(ctx, id, dir, refused)
	if _, err := checkoutput.AfterCommand(ctx, dir, "builder-DEV-1-t2"); err == nil {
		t.Error("the look before a refused command is still there")
	}

	// A commit puts the check's output back and says what it was; the
	// reviewer's notes folder is found; a role with neither finds nothing.
	written := func(context.Context) ([]checkoutput.File, error) {
		return checkoutput.Written(ctx, f.st, f.run.ID, "DEV-1")
	}
	if got := LocalFacts(ctx, id, HookPreToolUse, dir, cmd("t3", "git commit -m x"), written); len(got.CheckOutput) != 1 {
		t.Errorf("before a commit: %+v; want the check's output put back", got)
	}
	failing := func(context.Context) ([]checkoutput.File, error) { return nil, errors.New("conductor gone") }
	if got := LocalFacts(ctx, id, HookPreToolUse, dir, cmd("t4", "git commit -m x"), failing); got.CheckOutputErr != "conductor gone" {
		t.Errorf("a commit whose check output cannot be read: %+v; want why", got)
	}
	var write HookInput
	write.ToolName, write.ToolInput.FilePath = "Write", dir+"/notes.md"
	reviewer := Identity{Role: RoleReviewer, Agent: "reviewer-DEV-1", Ticket: "DEV-1"}
	if got := LocalFacts(ctx, reviewer, HookPreToolUse, dir, write, none); got.NotesRoot == "" || got.NotesErr != "" {
		t.Errorf("the reviewer's write: %+v; want its notes folder", got)
	}
	if got := LocalFacts(ctx, Identity{Role: RoleQA, Agent: "qa-DEV-1", Ticket: "DEV-1"}, HookStop, dir, write, none); got.NotesRoot != "" ||
		got.Wrote != nil || got.CheckOutput != nil {
		t.Errorf("QA's stop: %+v; want nothing", got)
	}
}

// A worker's hold on a check whose result the run's record says was
// delivered lets the command go, and the overdue marks it released are
// logged as afm's fault.
func TestAServerWithFactsReleasesADeliveredHoldAndLogsOverdueOnes(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	started := time.Now().Add(-time.Second)
	add := func(kind string, v any) {
		body, _ := json.Marshal(v)
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: kind, Subject: "DEV-1", Body: string(body)}); err != nil {
			t.Fatal(err)
		}
	}
	add(checkrun.EventFinished, checkrun.Result{Request: 41, Name: "make test", Passed: true, At: started})
	hold := checkoutput.Running{Check: "make test", Request: 41, Started: started, Timeout: time.Minute}
	overdue := checkoutput.Running{Check: "make lint", Started: started.Add(-time.Hour), Timeout: time.Minute}
	builder := f.builder(t).WithFacts(WorktreeFacts{Running: "make test", Hold: &hold, Overdue: []checkoutput.Running{overdue}})
	root := t.TempDir()
	if out := bash(t, builder, root, "touch x"); specific(out)["permissionDecision"] != "deny" {
		t.Errorf("a command while the check's result is not yet delivered = %v; want it held", out)
	}
	add(checkrun.EventDelivered, checkrun.Delivered{Request: 41})
	if out := bash(t, builder, root, "touch x"); out != nil {
		t.Errorf("a command once the check's result was delivered = %v; want it let go", out)
	}
	if got := f.kindsOf(t, EventCheckHoldOverdue); len(got) != 2 {
		t.Errorf("check_hold_overdue events = %d, want one for each of the two hook calls", len(got))
	}
}

// The conductor decides from a worker's facts as from its own worktree: a
// running check holds a builder's command, and a reviewer may write in the
// notes folder the worker found.
func TestAServerWithFactsDecidesFromThem(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	builder := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1").WithFacts(WorktreeFacts{Running: "make test"})
	if out := bash(t, builder, root, "touch x"); specific(out)["permissionDecision"] != "deny" {
		t.Errorf("a command while the worker's check runs = %v; want it held", out)
	}
	notes := t.TempDir()
	reviewer := f.server(t, RoleReviewer, "reviewer-DEV-1", "DEV-1").WithFacts(WorktreeFacts{NotesRoot: notes})
	edit := editor(t, reviewer, root)
	if out := edit("Write", "file_path", notes+"/notes/round-1.md"); out != nil {
		t.Errorf("the reviewer writing its notes = %v; want it let go", out)
	}
	if out := edit("Write", "file_path", root+"/fix.go"); specific(out)["permissionDecision"] != "deny" {
		t.Errorf("the reviewer writing the repo = %v; want it refused", out)
	}
	noNotes := f.server(t, RoleReviewer, "reviewer-DEV-1", "DEV-1").WithFacts(WorktreeFacts{NotesErr: "not a git worktree"})
	if out := editor(t, noNotes, root)("Write", "file_path", notes+"/notes/round-1.md"); specific(out)["permissionDecision"] != "deny" {
		t.Errorf("the reviewer writing with no notes folder found = %v; want it refused", out)
	}
}
