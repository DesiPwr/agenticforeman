package hub

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// WithReadOnly returns s with dirs no agent may edit under, such as where
// afm keeps reference repos' copies.
func (s *Server) WithReadOnly(dirs ...string) *Server {
	c := *s
	c.readOnly = append(append([]string{}, s.readOnly...), dirs...)
	return &c
}

// readOnlyEdit denies an edit to a file under one of s's read-only dirs.
// The dirs lie outside the worktree, where the lease check never looks.
func (s *Server) readOnlyEdit(ctx context.Context, root string, in HookInput) (HookOutput, bool) {
	p := in.ToolInput.FilePath
	if p == "" {
		p = in.ToolInput.NotebookPath
	}
	if p == "" || len(s.readOnly) == 0 {
		return HookOutput{}, false
	}
	if !filepath.IsAbs(p) {
		base := in.Cwd
		if base == "" {
			base = root
		}
		p = filepath.Join(base, p)
	}
	target := resolved(p)
	for _, dir := range s.readOnly {
		rel, err := filepath.Rel(resolved(dir), target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		reason := fmt.Sprintf("afm blocked this edit: %s is in a reference repo's read-only copy, which you may read but never change. "+
			"Make your change in your worktree instead.", p)
		body := map[string]string{"agent": s.id.Agent, "ticket": s.id.Ticket, "tool": in.ToolName, "path": p}
		if err := s.appendEvent(ctx, EventEditBlocked, "reference", body); err != nil {
			reason += " (afm could not log this: " + err.Error() + ")"
		}
		return deny(reason), true
	}
	return HookOutput{}, false
}
