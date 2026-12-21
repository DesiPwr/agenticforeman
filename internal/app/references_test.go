package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/reference"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// The pack's reference repos reach the planner: a ticket naming a listed
// one is planned, with its copy made beside the store, and a ticket naming
// a repo the pack does not list is held for a person.
func TestMakePlanHoldsATicketNamingAnUnlistedReferenceRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	src := t.TempDir()
	gitIn(t, src, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(src, "flow.md"), []byte("flow\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, src, "add", ".")
	gitIn(t, src, "commit", "-q", "-m", "flow")
	data := t.TempDir()
	t.Cleanup(func() { // the copies are read-only; let the test remove them
		_ = filepath.WalkDir(data, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o750)
			}
			return nil
		})
	})

	p := pack.Default()
	p.References = []reference.Repo{{Repo: "acme/proto", Path: src, Ref: "main"}}
	names := namesFrom(p, func(string) string { return "" }, filepath.Join(data, "afm.db"))
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{
		{Key: "BILL-12", Title: "Invoice API", Description: "Take the flow from acme/proto@main."},
		{Key: "BILL-13", Title: "Totals", Description: "Copy the flow from other/designs at 1234abcd."},
	}}}
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces")}}
	_, pl, err := makePlan(ctx, st, planOpts(t, t.TempDir()), names, tr, rt, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if len(pl.HeldTickets) != 1 || pl.HeldTickets[0].Key != "BILL-13" || !strings.Contains(pl.HeldTickets[0].Reason, "other/designs at 1234abcd") {
		t.Errorf("held = %+v, want only BILL-13, held on the unlisted repo", pl.HeldTickets)
	}
	copies, err := filepath.Glob(filepath.Join(data, "refs", "acme", "proto", "*", "flow.md"))
	if err != nil || len(copies) != 1 {
		t.Errorf("copies = %v, %v; want acme/proto copied beside the store", copies, err)
	}
}
