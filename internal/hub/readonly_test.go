package hub

import (
	"path/filepath"
	"strings"
	"testing"
)

// A reference repo's copy is read, never changed: the edit guard refuses
// any edit under it, whatever the ticket's leases, and lets reads through.
func TestPreToolUseRefusesAnEditUnderAReferenceRepo(t *testing.T) {
	f := newFixture(t)
	root, refs := t.TempDir(), t.TempDir()
	copyDir := filepath.Join(refs, "acme", "proto", "ff0a78ee")
	edit := editor(t, f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1").WithReadOnly(refs), root)

	for _, c := range []struct{ tool, field, path string }{
		{"Edit", "file_path", filepath.Join(copyDir, "calls", "reasons.md")},
		{"Write", "file_path", filepath.Join(copyDir, "new.md")},
		{"NotebookEdit", "notebook_path", filepath.Join(copyDir, "n.ipynb")},
		{"Write", "file_path", filepath.Join(root, "..", filepath.Base(refs), "x.md")}, // spelled through ..
	} {
		sp := specific(edit(c.tool, c.field, c.path))
		reason, _ := sp["permissionDecisionReason"].(string)
		if sp["permissionDecision"] != "deny" || !strings.Contains(reason, "read-only") {
			t.Errorf("%s %s = %v, want a deny saying it is read-only", c.tool, c.path, sp)
		}
	}
	if out := edit("Read", "file_path", filepath.Join(copyDir, "calls", "reasons.md")); out != nil {
		t.Errorf("Read of a reference file = %v, want it allowed", out)
	}
	if out := edit("Edit", "file_path", filepath.Join(root, "web", "page.go")); out != nil {
		t.Errorf("edit in the worktree = %v, want it allowed", out)
	}
	if got := len(f.eventsOf(t, EventEditBlocked)); got != 4 {
		t.Errorf("%d edit_blocked events, want 4", got)
	}
}
