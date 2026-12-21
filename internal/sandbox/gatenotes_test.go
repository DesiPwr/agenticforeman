package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// The gate skill's notes outlive the worktree going when the pull request
// opens, and go once it merges and the ticket leaves the run.
func TestGateNotesStayUntilTheTicketMerges(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t)
	ctx := context.Background()
	sb := committedSandbox(t, m, "DEV-7")
	notes, err := gatenotes.Notes(ctx, sb.Dir, "DEV-7")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, notes, "n.md", "kept\n")
	other, err := gatenotes.Notes(ctx, sb.Dir, "DEV-8")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Ready(ctx, sb); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if !exists(filepath.Join(notes, "n.md")) {
		t.Fatal("notes went with the worktree, want them kept while the ticket is in the run")
	}
	if err := m.Merged(ctx, sb); err != nil {
		t.Fatalf("Merged: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(notes)); !os.IsNotExist(err) {
		t.Fatalf("gate folder after merge: %v, want it removed", err)
	}
	if !exists(other) {
		t.Fatal("another ticket's notes went too")
	}
}
