package pushcheck

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func write(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// repo is a real git repo whose main has api/old.go and README.md, checked
// out on branch afm/dev-2.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "config", "user.name", "Test")
	git(t, dir, "config", "user.email", "test@example.com")
	write(t, dir, "README.md", "hi\n")
	write(t, dir, "api/old.go", "package api\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "base")
	git(t, dir, "checkout", "-q", "-b", "afm/dev-2")
	return dir
}

func setup(t *testing.T) (*Checker, *store.Store, int64) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSurface(ctx, store.Surface{RunID: run.ID, Name: "invoice-api", Paths: []string{"api/"}}); err != nil {
		t.Fatal(err)
	}
	c, err := New(st, run.ID, "main", "origin")
	if err != nil {
		t.Fatal(err)
	}
	return c, st, run.ID
}

func TestAPushTouchingAnUnleasedSurfaceIsRefusedEvenFromTheShell(t *testing.T) {
	c, st, runID := setup(t)
	ctx := context.Background()
	dir := repo(t)

	// Outside every surface: no lease needed.
	write(t, dir, "docs/notes.md", "notes\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "docs")
	if err := c.Check(ctx, "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Fatalf("Check with no surface touched = %v, want nil", err)
	}

	// A file written straight to disk, as `echo > api/x.go` would, never
	// passes the edit hook; the push check still sees it in the branch.
	write(t, dir, "api/x.go", "package api\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "shell edit")
	err := c.Check(ctx, "DEV-2", dir, "afm/dev-2")
	if !errors.Is(err, ErrUnleased) {
		t.Fatalf("Check = %v, want ErrUnleased", err)
	}
	for _, want := range []string{"api/x.go", "invoice-api", "DEV-2"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Check error %q does not name %s", err, want)
		}
	}

	// Another ticket's lease does not cover this one; its own does.
	other, _ := st.RequestLease(ctx, store.Lease{RunID: runID, Surface: "invoice-api", TicketKey: "DEV-3"})
	_ = st.SetLeaseState(ctx, runID, other.ID, store.LeaseGranted, "")
	if err := c.Check(ctx, "DEV-2", dir, "afm/dev-2"); !errors.Is(err, ErrUnleased) {
		t.Errorf("Check under another ticket's lease = %v, want ErrUnleased", err)
	}
	mine, _ := st.RequestLease(ctx, store.Lease{RunID: runID, Surface: "invoice-api", TicketKey: "DEV-2"})
	_ = st.SetLeaseState(ctx, runID, mine.ID, store.LeaseGranted, "")
	if err := c.Check(ctx, "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Errorf("Check under the ticket's own lease = %v, want nil", err)
	}
}

// DEV-73 claimed a surface, was granted it, edited a file under it
// and released the lease as its brief asks; the push was then refused.
func TestAPushUnderALeaseReleasedAfterTheEditIsAccepted(t *testing.T) {
	c, st, runID := setup(t)
	ctx := context.Background()
	dir := repo(t)
	if err := st.SaveSurface(ctx, store.Surface{RunID: runID, Name: "billing", Paths: []string{"billing/"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSurface(ctx, store.Surface{RunID: runID, Name: "ledger", Paths: []string{"ledger/"}}); err != nil {
		t.Fatal(err)
	}

	mine, err := st.RequestLease(ctx, store.Lease{RunID: runID, Surface: "invoice-api", TicketKey: "DEV-2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLeaseState(ctx, runID, mine.ID, store.LeaseGranted, ""); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "api/finished.go", "package api\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "edit under the lease")
	if err := st.SetLeaseState(ctx, runID, mine.ID, store.LeaseReleased, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Check(ctx, "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Fatalf("Check after granting then releasing = %v, want nil", err)
	}

	// A refused lease never covered anything.
	refused, err := st.RequestLease(ctx, store.Lease{RunID: runID, Surface: "billing", TicketKey: "DEV-2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLeaseState(ctx, runID, refused.ID, store.LeaseRefused, ""); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "billing/x.go", "package billing\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "edit under a refused lease")
	err = c.Check(ctx, "DEV-2", dir, "afm/dev-2")
	if !errors.Is(err, ErrUnleased) || !strings.Contains(err.Error(), "billing/x.go") {
		t.Fatalf("Check under a refused lease = %v, want ErrUnleased naming billing/x.go", err)
	}
	if strings.Contains(err.Error(), "api/finished.go") {
		t.Errorf("Check error %q names api/finished.go, which the released lease covers", err)
	}

	// Nor does a surface the ticket never asked for.
	git(t, dir, "rm", "-q", "billing/x.go")
	write(t, dir, "ledger/y.go", "package ledger\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "edit with no lease")
	err = c.Check(ctx, "DEV-2", dir, "afm/dev-2")
	if !errors.Is(err, ErrUnleased) || !strings.Contains(err.Error(), "ledger/y.go") {
		t.Errorf("Check with no lease requested = %v, want ErrUnleased naming ledger/y.go", err)
	}
}

// A builder that changes files only from the shell never touches its lease,
// so the lease goes idle; while the ticket builds, it must still cover the push.
func TestAShellChangeUnderAnIdleLeaseOfABuildingTicketIsAccepted(t *testing.T) {
	c, st, runID := setup(t)
	ctx := context.Background()
	dir := repo(t)
	if err := st.SaveTicket(ctx, store.Ticket{RunID: runID, Key: "DEV-2", State: "building"}); err != nil {
		t.Fatal(err)
	}
	mine, _ := st.RequestLease(ctx, store.Lease{RunID: runID, Surface: "invoice-api", TicketKey: "DEV-2"})
	_ = st.SetLeaseState(ctx, runID, mine.ID, store.LeaseGranted, "")
	write(t, dir, "api/gen.go", "package api\n") // as a code generator would
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "generate")

	// Every lease is idle by now.
	if _, err := st.ExpireIdleLeases(ctx, runID, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("ExpireIdleLeases: %v", err)
	}
	if err := c.Check(ctx, "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Errorf("Check under the building ticket's idle lease = %v, want nil", err)
	}
}

func TestMovingAFileOutOfASurfaceCountsAsTouchingIt(t *testing.T) {
	c, _, _ := setup(t)
	dir := repo(t)
	if err := os.Mkdir(filepath.Join(dir, "lib"), 0o750); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "mv", "api/old.go", "lib/old.go")
	git(t, dir, "commit", "-q", "-m", "move")
	err := c.Check(context.Background(), "DEV-2", dir, "afm/dev-2")
	if !errors.Is(err, ErrUnleased) || !strings.Contains(err.Error(), "api/old.go") {
		t.Errorf("Check after moving api/old.go out = %v, want it refused naming api/old.go", err)
	}
}

// pushed gives dir a bare remote named origin holding its branch as it is
// now, as afm's push leaves it.
func pushed(t *testing.T, dir string) {
	t.Helper()
	bare := t.TempDir()
	git(t, bare, "init", "-q", "--bare")
	git(t, dir, "remote", "add", "origin", bare)
	git(t, dir, "push", "-q", "origin", "refs/heads/afm/dev-2:refs/heads/afm/dev-2")
}

// a fix round on a pull request an earlier run opened holds no
// lease in this run on what that run pushed; only what this push changes
// needs one.
func TestAPushIsCheckedOnlyOnWhatItChanges(t *testing.T) {
	c, _, _ := setup(t)
	ctx := context.Background()
	dir := repo(t)
	write(t, dir, "api/x.go", "package api\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "an earlier run's build")
	pushed(t, dir)

	write(t, dir, "docs/notes.md", "notes\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "the fix")
	if err := c.Check(ctx, "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Fatalf("Check of a push changing only docs = %v, want nil", err)
	}
	if got, err := c.PushSurfaces(ctx, "DEV-2", dir, "afm/dev-2"); err != nil || len(got) != 0 {
		t.Errorf("PushSurfaces of a push changing only docs = %v, %v, want none", got, err)
	}

	write(t, dir, "api/y.go", "package api\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "the fix touches the api")
	err := c.Check(ctx, "DEV-2", dir, "afm/dev-2")
	if !errors.Is(err, ErrUnleased) || !strings.Contains(err.Error(), "api/y.go") || strings.Contains(err.Error(), "api/x.go") {
		t.Errorf("Check of a push changing api/y.go = %v, want it refused naming api/y.go alone", err)
	}
	if got, err := c.PushSurfaces(ctx, "DEV-2", dir, "afm/dev-2"); err != nil || len(got) != 1 || got[0] != "invoice-api" {
		t.Errorf("PushSurfaces = %v, %v, want invoice-api", got, err)
	}
}

// UnleasedSurfaces names the surfaces Check would refuse a push for, less
// any the DB agent grants, and none once the ticket was granted one.
func TestUnleasedSurfacesAreThoseCheckRefuses(t *testing.T) {
	c, st, runID := setup(t)
	ctx := context.Background()
	if err := st.SaveSurface(ctx, store.Surface{RunID: runID, Name: "schema", Paths: []string{"db/"}, Owner: "db"}); err != nil {
		t.Fatal(err)
	}
	dir := repo(t)
	write(t, dir, "api/x.go", "package api\n")
	write(t, dir, "db/001.sql", "select 1;\n")
	write(t, dir, "docs/notes.md", "notes\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "work")
	if got, err := c.UnleasedSurfaces(ctx, "DEV-2", dir, "afm/dev-2"); err != nil || len(got) != 1 || got[0] != "invoice-api" {
		t.Fatalf("UnleasedSurfaces = %v, %v, want invoice-api", got, err)
	}
	if _, err := st.GrantPushLeases(ctx, runID, "DEV-2", []string{"invoice-api"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReleaseTicketLeases(ctx, runID, "DEV-2", "done"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.UnleasedSurfaces(ctx, "DEV-2", dir, "afm/dev-2"); err != nil || len(got) != 0 {
		t.Errorf("UnleasedSurfaces once granted and released = %v, %v, want none", got, err)
	}
}

func TestCheckFailsClosed(t *testing.T) {
	c, _, _ := setup(t)
	if err := c.Check(context.Background(), "DEV-2", t.TempDir(), "afm/dev-2"); err == nil {
		t.Error("Check outside a git repo = nil, want an error: an unchecked push is refused")
	}
	if err := c.Check(context.Background(), "DEV-2", repo(t), "-x"); err == nil {
		t.Error("Check of an option-like branch = nil, want an error")
	}
}

func TestNewNeedsEverything(t *testing.T) {
	if _, err := New(nil, 1, "main", "origin"); err == nil {
		t.Error("New with no store succeeded")
	}
	if _, err := New(&store.Store{}, 0, "main", "origin"); err == nil {
		t.Error("New with no run succeeded")
	}
	if _, err := New(&store.Store{}, 1, "", "origin"); err == nil {
		t.Error("New with no base succeeded")
	}
}
