package hub

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// worktree is what the hooks read and change in an agent's worktree. On
// the conductor it is the worktree itself; for an agent on a worker it is
// what the worker's hook found there, as the worktree is not on the
// conductor.
type worktree interface {
	// checkOutput puts back the check output written lists that is still
	// in root, and returns it.
	checkOutput(ctx context.Context, root string, written func(context.Context) ([]checkoutput.File, error)) ([]checkoutput.File, error)
	// beforeCommand looks before a builder's shell command and holds it
	// while a check runs there that ended does not say is over. It returns
	// the overdue marks it released, for the caller to log as afm's fault.
	beforeCommand(ctx context.Context, root string, c checkoutput.Command,
		ended func(checkoutput.Running) bool) ([]checkoutput.Running, error)
	afterCommand(ctx context.Context, root, id string) ([]string, error)
	notesRoot(ctx context.Context, root, ticket string) (string, error)
}

// localWorktree is the worktree on this machine.
type localWorktree struct{}

func (localWorktree) checkOutput(ctx context.Context, root string,
	written func(context.Context) ([]checkoutput.File, error)) ([]checkoutput.File, error) {
	files, err := written(ctx)
	if err != nil {
		return nil, err
	}
	found, err := checkoutput.Present(ctx, root, files)
	if err != nil {
		return nil, fmt.Errorf("read the worktree: %w", err)
	}
	if err := checkoutput.Restore(ctx, root, found); err != nil {
		return nil, fmt.Errorf("put back %s: %w", checkoutput.Names(found), err)
	}
	return found, nil
}

func (localWorktree) beforeCommand(ctx context.Context, root string, c checkoutput.Command,
	ended func(checkoutput.Running) bool) ([]checkoutput.Running, error) {
	return checkoutput.BeforeCommand(ctx, root, c, ended) //nolint:wrapcheck // the caller reads its type
}

func (localWorktree) afterCommand(ctx context.Context, root, id string) ([]string, error) {
	return checkoutput.AfterCommand(ctx, root, id) //nolint:wrapcheck // the caller drops it
}

func (localWorktree) notesRoot(ctx context.Context, root, ticket string) (string, error) {
	return gatenotes.Root(ctx, root, ticket) //nolint:wrapcheck // the caller drops it
}

// WorktreeFacts are what a hook on a worker found in the agent's worktree,
// for the conductor to decide the hook with as it would with the worktree
// in hand. They carry paths and check names only, never a file's contents.
type WorktreeFacts struct {
	// CheckOutput is the check output the worker put back before a commit;
	// CheckOutputErr why it could not look.
	CheckOutput    []checkoutput.File `json:"check_output,omitempty"`
	CheckOutputErr string             `json:"check_output_err,omitempty"`
	// Running is the check running in the worktree that holds a builder's
	// shell command, and Hold its mark: when it started, its request and
	// timeout. The conductor lets the command go when the run's record
	// says that check's result was delivered.
	Running string               `json:"running,omitempty"`
	Hold    *checkoutput.Running `json:"hold,omitempty"`
	// Overdue are the marks the worker released as past their check's
	// timeout, for the conductor to log as afm's own fault.
	Overdue []checkoutput.Running `json:"overdue,omitempty"`
	// Wrote are the files a builder's shell command wrote.
	Wrote []string `json:"wrote,omitempty"`
	// NotesRoot is the ticket's gate notes folder; NotesErr why there is none.
	NotesRoot string `json:"notes_root,omitempty"`
	NotesErr  string `json:"notes_err,omitempty"`
}

// WithFacts returns s deciding hooks from what a worker found in the
// agent's worktree, rather than from a worktree on this machine.
func (s *Server) WithFacts(f WorktreeFacts) *Server {
	c := *s
	c.wt = factsWorktree(f)
	return &c
}

// tree is the worktree s's hooks read.
func (s *Server) tree() worktree {
	if s.wt == nil {
		return localWorktree{}
	}
	return s.wt
}

type factsWorktree WorktreeFacts

func (f factsWorktree) checkOutput(context.Context, string, func(context.Context) ([]checkoutput.File, error)) ([]checkoutput.File, error) {
	if f.CheckOutputErr != "" {
		return nil, errors.New(f.CheckOutputErr)
	}
	return f.CheckOutput, nil
}

func (f factsWorktree) beforeCommand(context.Context, string, checkoutput.Command,
	func(checkoutput.Running) bool) ([]checkoutput.Running, error) {
	switch {
	case f.Hold != nil:
		return f.Overdue, &checkoutput.CheckRunningError{Running: *f.Hold}
	case f.Running != "":
		return f.Overdue, &checkoutput.CheckRunningError{Running: checkoutput.Running{Check: f.Running}}
	}
	return f.Overdue, nil
}

func (f factsWorktree) afterCommand(context.Context, string, string) ([]string, error) {
	return f.Wrote, nil
}

func (f factsWorktree) notesRoot(context.Context, string, string) (string, error) {
	if f.NotesErr != "" || f.NotesRoot == "" {
		return "", errors.New(f.NotesErr)
	}
	return f.NotesRoot, nil
}

// LocalFacts does, on a worker, the part of one hook call that needs the
// agent's worktree, and returns what it found for the conductor to decide
// the call with: it puts back check output before a commit, looks at the
// worktree before and after a builder's shell command, and finds the gate
// notes folder. written reads the check output the conductor recorded.
// A look taken before a command the conductor then refuses must be
// dropped with DropLook.
func LocalFacts(ctx context.Context, id Identity, event, root string, in HookInput,
	written func(context.Context) ([]checkoutput.File, error)) WorktreeFacts {
	s := &Server{id: id}
	switch event {
	case HookPreToolUse:
		return s.factsBefore(ctx, root, in, written)
	case HookPostToolUse, HookPostToolUseFailure:
		var f WorktreeFacts
		if s.builderCommand(in) {
			f.Wrote, _ = localWorktree{}.afterCommand(ctx, root, s.commandID(in))
		}
		return f
	}
	return WorktreeFacts{}
}

// factsBefore is LocalFacts for a pre-tool-use hook.
func (s *Server) factsBefore(ctx context.Context, root string, in HookInput,
	written func(context.Context) ([]checkoutput.File, error)) WorktreeFacts {
	var f WorktreeFacts
	wt := localWorktree{}
	if s.id.Ticket != "" && in.ToolName == "Bash" && isCommit(in.ToolInput.Command) {
		found, err := wt.checkOutput(ctx, root, written)
		f.CheckOutput, f.CheckOutputErr = found, errText(err)
	}
	if s.builderCommand(in) {
		// The worker holds no run record to tell a delivered check by: the
		// conductor decides that from the hold.
		overdue, err := wt.beforeCommand(ctx, root, s.command(in), nil)
		f.Overdue = overdue
		var running *checkoutput.CheckRunningError
		if errors.As(err, &running) {
			f.Running, f.Hold = running.Check, &running.Running
		}
	}
	if s.id.Role == RoleReviewer && s.id.Ticket != "" && slices.Contains(notesTools, in.ToolName) {
		notes, err := wt.notesRoot(ctx, root, s.id.Ticket)
		f.NotesRoot, f.NotesErr = notes, errText(err)
	}
	return f
}

// errText is err's text, empty for none.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// DropLook drops the look LocalFacts took before a builder's shell command
// the conductor refused: no post hook comes for it, and a look left behind
// would hold the next check.
func DropLook(ctx context.Context, id Identity, root string, in HookInput) {
	s := &Server{id: id}
	if s.builderCommand(in) {
		_, _ = localWorktree{}.afterCommand(ctx, root, s.commandID(in))
	}
}
