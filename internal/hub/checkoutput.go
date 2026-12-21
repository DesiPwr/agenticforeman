package hub

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
)

// EventCommitRefused is the event a commit refused for check output leaves.
const EventCommitRefused = "commit_refused"

// commitCmd finds a git commit anywhere in a shell command, past git's own
// options such as -C dir.
var commitCmd = regexp.MustCompile(`(?:^|[;&|(\s])git(?:\s+-\S+(?:\s+[^-\s;&|]\S*)?)*\s+commit\b`)

func isCommit(command string) bool { return commitCmd.MatchString(command) }

// checkOutputCommit refuses a commit while files afm's checks wrote are still
// in the worktree as the checks left them, and puts them back itself:
// builders may not git rm or restore, and `git add -A` would commit them.
// It fails closed, as the other hooks do.
func (s *Server) checkOutputCommit(ctx context.Context, root string, in HookInput) (HookOutput, bool) {
	if s.id.Ticket == "" || in.ToolName != "Bash" || !isCommit(in.ToolInput.Command) {
		return HookOutput{}, false
	}
	found, err := s.checkOutput(ctx, root)
	if err != nil {
		return deny(fmt.Sprintf("afm could not check this commit for files its own checks wrote, so it is blocked: %v", err)), true
	}
	if len(found) == 0 {
		return HookOutput{}, false
	}
	names := byCheckRun(found)
	reason := fmt.Sprintf("afm refused this commit: %s %s output of afm's own checks or stack, not your work, and is never "+
		"committed. afm has already put them back as they were before the check ran, so you need do nothing about them. "+
		"Run your commit again.", names, verb(len(found)))
	body := map[string]any{"agent": s.id.Agent, "ticket": s.id.Ticket, "files": found}
	if err := s.appendEvent(ctx, EventCommitRefused, s.id.Ticket, body); err != nil {
		reason += " (afm could not log this: " + err.Error() + ")"
	}
	return deny(reason), true
}

// checkOutput puts back the ticket's check output still in root and returns
// it.
func (s *Server) checkOutput(ctx context.Context, root string) ([]checkoutput.File, error) {
	return s.tree().checkOutput(ctx, root, func(ctx context.Context) ([]checkoutput.File, error) { //nolint:wrapcheck // it says what it read
		return checkoutput.Written(ctx, s.st, s.id.RunID, s.id.Ticket)
	})
}

// watch runs check and records the files the ticket's stack wrote in its
// worktree dir meanwhile. A record that cannot be made leaves the check be:
// the commit hook then has less to refuse, and review still flags output.
func (s *Server) watch(ctx context.Context, dir string, mark checkoutput.Running, check func()) {
	if dir == "" {
		check()
		return
	}
	w, err := checkoutput.RunMarked(ctx, dir, mark, check)
	if w.Waited != nil {
		w.Waited.Ticket = s.id.Ticket
		_ = s.appendEvent(ctx, checkoutput.EventWaited, s.id.Ticket, w.Waited)
	}
	if err != nil || len(w.Files) == 0 {
		return
	}
	_ = s.appendEvent(ctx, checkoutput.EventWrote, s.id.Ticket, w)
}

// byCheckRun lists the files with the check run that wrote each, so a
// refusal can be traced to the run's record of it.
func byCheckRun(files []checkoutput.File) string {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = fmt.Sprintf("%s (written by %s, check run %d)", f.Path, cmp.Or(f.Check, "a check"), f.Run)
	}
	return strings.Join(names, ", ")
}

// builderCommand is a shell command of the ticket's builder that may write
// files: anything but a commit, which the commit hook looks at instead.
// Checks run through the hub's tools, never as the builder's commands.
func (s *Server) builderCommand(in HookInput) bool {
	return s.id.Ticket != "" && s.id.Role == RoleBuilder && in.ToolName == "Bash" && !isCommit(in.ToolInput.Command)
}

// commandID names one shell command across its two hook calls.
func (s *Server) commandID(in HookInput) string {
	return s.id.Agent + "-" + in.ToolUseID
}

func (s *Server) command(in HookInput) checkoutput.Command {
	return checkoutput.Command{ID: s.commandID(in), Line: in.ToolInput.Command, Transcript: in.TranscriptPath, ToolUseID: in.ToolUseID}
}

// builderWrote records the files a builder's edit or shell command wrote,
// so the commit hook never takes them for a check's output, even when a
// later check sees them still changed. It runs for failed calls too: a
// command that exits non-zero may have written files, and its look must go
// or it holds the next check.
func (s *Server) builderWrote(ctx context.Context, root string, in HookInput) {
	if s.id.Ticket == "" || s.id.Role != RoleBuilder {
		return
	}
	ed := checkoutput.Edit{Agent: s.id.Agent, Tool: in.ToolName}
	switch {
	case slices.Contains(editTools, in.ToolName):
		if rel, ok := repoPath(root, in); ok {
			ed.Paths = []string{rel}
		}
	case s.builderCommand(in):
		ed.Paths, _ = s.tree().afterCommand(ctx, root, s.commandID(in))
	}
	if len(ed.Paths) == 0 {
		return
	}
	ed.At = time.Now()
	_ = s.appendEvent(ctx, checkoutput.EventBuilderWrote, s.id.Ticket, ed)
}

func verb(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}
