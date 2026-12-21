package hub

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/gatecmd"
	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// reviewerReads are the shell commands every reviewer may run: reading git
// history, as its allowed tools say.
var reviewerReads = []string{"git diff *", "git log *", "git show *"}

// reviewerWrite denies the reviewer any tool that writes files and any
// shell command but its own git reads and the commands a pack's gate_tools
// grant it, alone or joined in pipelines and lists. The reviewer's allowed
// tools say the same, but a skill it invokes may allow more in its
// frontmatter (a pack's review gate), and this hook holds whatever the
// skill says.
func (s *Server) reviewerWrite(ctx context.Context, root string, in HookInput) (HookOutput, bool) {
	if s.id.Role != RoleReviewer {
		return HookOutput{}, false
	}
	if slices.Contains(notesTools, in.ToolName) && s.inNotes(ctx, root, in.ToolInput.FilePath) {
		return HookOutput{}, false
	}
	if slices.Contains(editTools, in.ToolName) {
		return deny("afm refused this: the reviewer never changes files. Report what should change as a finding instead."), true
	}
	if in.ToolName != "Bash" {
		return HookOutput{}, false
	}
	cmd := in.ToolInput.Command
	if err := gatecmd.Check(cmd, cmp.Or(in.Cwd, root), root); err != nil {
		return deny("afm refused this command: " + err.Error() + ". The reviewer never writes to the repo or its remote; " +
			"run it without that, or report it as not run in your verdict."), true
	}
	if err := gatecmd.Granted(cmd, slices.Concat(reviewerReads, s.gateCmds)); err != nil {
		return deny("afm refused this command: " + err.Error() + ". The reviewer may only run git diff, git log and git show" +
			s.gateCmdsNote() + ", alone or joined with |, &&, || and ;. Report a check you could not run in your verdict."), true
	}
	// Claude Code's own allow rules may not split a chain into its parts,
	// and would refuse one of granted commands; afm has checked each part.
	return allow(), true
}

// notesTools are the tools a gate skill keeps its notes with.
var notesTools = []string{"Write", "Edit", "MultiEdit"}

// inNotes reports whether path is inside the reviewer's ticket's gate notes
// folder, as written or with its folder's symlinks resolved.
func (s *Server) inNotes(ctx context.Context, root, path string) bool {
	if s.id.Ticket == "" || path == "" {
		return false
	}
	notes, err := s.tree().notesRoot(ctx, root, s.id.Ticket)
	if err != nil {
		return false
	}
	notes = filepath.Join(notes, "notes")
	if gatenotes.Inside(path, notes) {
		return true
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(filepath.Clean(path)))
	return err == nil && gatenotes.Inside(filepath.Join(dir, filepath.Base(path)), notes)
}

// gateCmdsNote names the commands the pack's gate_tools grant, if any.
func (s *Server) gateCmdsNote() string {
	if len(s.gateCmds) == 0 {
		return ""
	}
	return ", and the review gate's commands: " + strings.Join(s.gateCmds, ", ")
}
