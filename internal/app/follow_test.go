package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

const (
	lookupV19 = "# LookUp\n\nVersion: 1.9\n\n### 1 Search\n\nA search returns matches.\n\n### 3 Audit\n\nEvery search is logged.\n"
	// v1.10 rewords 1, adds 2 and keeps 3.
	lookupV110 = "# LookUp\n\nVersion: 1.10\n\n### 1 Search\n\nA search returns matches within a second.\n\n### 2 Export\n\n" +
		"Results export to CSV.\n\n### 3 Audit\n\nEvery search is logged.\n"
)

// reviewQuestion is review's output: one question for a person about the
// reworded clause.
const reviewQuestion = `{"answered": [], "questions": [{"id": "Q1", "question": "Is a second the p95?", "owner": "product",
	"options": ["p95", "p99"], "recommended": 1, "clauses": ["lookup@v1.10#1.s1"]}]}`

// reviewAgents are intake agents that also keep the clauses each turn was
// given.
type reviewAgents struct {
	intakeAgents
	clauses []string
}

func (r *reviewAgents) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	_, rest, _ := strings.Cut(req.Prompt, "The intake directory is ")
	dir, _, _ := strings.Cut(rest, ". ")
	data, err := os.ReadFile(filepath.Join(dir, intake.ClausesFile))
	if err != nil {
		return runtime.Result{}, fmt.Errorf("read the clauses: %w", err)
	}
	r.clauses = append(r.clauses, string(data))
	return r.intakeAgents.Start(ctx, req)
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// publish commits text as docs/lookup.md in repo.
func publish(t *testing.T, repo, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "docs", "lookup.md"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "docs/lookup.md")
	gitIn(t, repo, "commit", "-q", "-m", "lookup")
}

// followFixture is a backend that took lookup v1.9 in by hand, with
// clause 1 carried by LOOK-1, and follows docs/lookup.md in a clone of the
// repository v1.9 was published in.
func followFixture(t *testing.T) (b *backend, agents *reviewAgents, origin string, f api.Followed) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	origin, clone := filepath.Join(root, "product"), filepath.Join(root, "clone")
	gitIn(t, root, "init", "-q", "-b", "main", origin)
	publish(t, origin, lookupV19)
	gitIn(t, root, "clone", "-q", origin, clone)

	st := seededStore(t, filepath.Join(root, "afm.db"))
	agents = &reviewAgents{intakeAgents: intakeAgents{writes: map[string]map[string]string{
		intake.RoleReview: {intake.QuestionsFile: reviewQuestion}}}}
	b = newBackend(st, backendConfig{StorePath: filepath.Join(root, "afm.db"),
		IntakeRuntime: func(pack.Pack) (intake.Runner, error) { return agents, nil }})
	if _, err := b.Intake(ctx, api.IntakeRequest{Name: "lookup", Epic: "DEV-1", Format: "markdown", Text: lookupV19}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetLedger(ctx, api.LedgerEntry{Clause: "lookup@v1.9#1.s1", Ticket: "LOOK-1", State: store.LedgerCarried}); err != nil {
		t.Fatal(err)
	}
	var err error
	f, err = b.Follow(ctx, api.FollowRequest{Path: filepath.Join(clone, "docs", "lookup.md"), Epic: "DEV-1", Repo: root, By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	return b, agents, origin, f
}

// checkNow reads every followed document and waits for the reviews it
// started.
func checkNow(t *testing.T, b *backend) {
	t.Helper()
	b.checkFollows(context.Background())
	b.wg.Wait()
}

func documentItems(t *testing.T, b *backend) []api.InboxItem {
	t.Helper()
	items, err := b.Inbox(context.Background(), api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	var out []api.InboxItem
	for _, it := range items {
		if it.Kind == api.InboxDocument {
			out = append(out, it)
		}
	}
	return out
}

func textHas(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(text, s) {
			t.Errorf("text %q lacks %q", text, s)
		}
	}
}

func onlyFollowed(t *testing.T, b *backend) api.Followed {
	t.Helper()
	fs, err := b.Following(context.Background())
	if err != nil || len(fs) != 1 {
		t.Fatalf("Following = %+v, %v; want one", fs, err)
	}
	return fs[0]
}

func TestFollowRegistersAndReadsTheDocument(t *testing.T) {
	t.Parallel()
	b, agents, _, f := followFixture(t)
	if f.ID == 0 || f.Name != "lookup" || f.Latest != "1.9" || f.ReadAt == nil || f.Error != "" || f.Unversioned != "" {
		t.Errorf("Follow = %+v; want lookup, read once, at v1.9", f)
	}
	if got := onlyFollowed(t, b); got.Latest != "1.9" || got.ReadAt == nil || got.LatestIntake == 0 {
		t.Errorf("Following = %+v", got)
	}
	if ds, _ := b.IntakeDocs(context.Background()); len(ds) != 1 || len(agents.reqs) != 0 {
		t.Errorf("following v1.9, taken in already, made %d intakes and %d turns; want 1 and 0", len(ds), len(agents.reqs))
	}
	if items := documentItems(t, b); len(items) != 0 {
		t.Errorf("inbox = %+v; want nothing for an unchanged version", items)
	}
}

func TestFollowTakesInANewVersionAsADelta(t *testing.T) {
	t.Parallel()
	b, agents, origin, _ := followFixture(t)
	ctx := context.Background()
	publish(t, origin, lookupV110)
	checkNow(t, b)

	ds, err := b.IntakeDocs(ctx)
	if err != nil || len(ds) != 2 || ds[0].Version != "1.10" || ds[0].DeltaFrom != "1.9" || ds[0].Epic != "DEV-1" {
		t.Fatalf("IntakeDocs = %+v, %v; want v1.10 taken in as a delta of v1.9", ds, err)
	}
	if ds[0].Repo != filepath.Dir(origin) {
		t.Errorf("v1.10's repo = %q; want the follow's, %q", ds[0].Repo, filepath.Dir(origin))
	}
	if len(agents.reqs) != 1 || agents.reqs[0].Agent.Role != intake.RoleReview || agents.reqs[0].Dir != filepath.Dir(origin) {
		t.Fatalf("turns = %+v; want one review in the repo given at follow time", agents.reqs)
	}
	if c := agents.clauses[0]; !strings.Contains(c, "lookup@v1.10#1.s1") || !strings.Contains(c, "lookup@v1.10#2.s1") || strings.Count(c, `"id"`) != 2 {
		t.Errorf("review was given %s; want only the changed and added clauses", c)
	}
	items := documentItems(t, b)
	if len(items) != 1 {
		t.Fatalf("inbox document items = %+v; want one", items)
	}
	it := items[0]
	want := api.VersionNews{Doc: "lookup", Version: "1.10", From: "1.9", Changed: 1, Added: 1, Edits: 1, Tickets: 1, Questions: 1}
	got := withoutReport(t, it, 2)
	if it.Intake != ds[0].ID || !reflect.DeepEqual(got, want) {
		t.Errorf("item = %+v %+v; want intake %d with %+v", it, it.Version, ds[0].ID, want)
	}
	textHas(t, it.Text, "lookup v1.10", "1 changed, 1 added, 0 removed", "1 proposed edit", "1 proposed new ticket", "1 open question",
		"afm intake show")
	if got := onlyFollowed(t, b); got.Latest != "1.10" || got.LatestIntake != ds[0].ID {
		t.Errorf("Following = %+v; want v1.10 the latest", got)
	}

	// The same version again takes nothing in and asks nothing more.
	checkNow(t, b)
	if ds, _ := b.IntakeDocs(ctx); len(ds) != 2 || len(agents.reqs) != 1 || len(documentItems(t, b)) != 1 {
		t.Errorf("a second read made %d intakes, %d turns, %d items; want 2, 1, 1", len(ds), len(agents.reqs), len(documentItems(t, b)))
	}
}

// withoutReport is the item's news less its report, which has n clauses.
func withoutReport(t *testing.T, it api.InboxItem, n int) api.VersionNews {
	t.Helper()
	if it.Version == nil || len(it.Version.Report) != n {
		t.Fatalf("item = %+v %+v; want a report of %d clauses", it, it.Version, n)
	}
	got := *it.Version
	got.Report = nil
	return got
}

func TestFollowRecordsAFailedFetch(t *testing.T) {
	t.Parallel()
	b, agents, origin, f := followFixture(t)
	if err := os.RemoveAll(origin); err != nil {
		t.Fatal(err)
	}
	checkNow(t, b)
	got := onlyFollowed(t, b)
	if !strings.Contains(got.Error, "fetch") || got.ReadAt == nil || !got.ReadAt.Equal(*f.ReadAt) || got.CheckedAt == nil {
		t.Errorf("Following = %+v; want the fetch error and the last good read kept", got)
	}
	if ds, _ := b.IntakeDocs(context.Background()); len(ds) != 1 || len(agents.reqs) != 0 || len(documentItems(t, b)) != 0 {
		t.Errorf("a failed fetch made %d intakes, %d turns; want none new", len(ds), len(agents.reqs))
	}
}

func TestFollowReportsTextChangedWithoutANewVersion(t *testing.T) {
	t.Parallel()
	b, agents, origin, _ := followFixture(t)
	publish(t, origin, strings.Replace(lookupV19, "returns matches", "returns every match", 1))
	checkNow(t, b)
	if got := onlyFollowed(t, b); got.Unversioned != "1.9" || got.Error != "" {
		t.Errorf("Following = %+v; want it changed without a new version", got)
	}
	if ds, _ := b.IntakeDocs(context.Background()); len(ds) != 1 || len(agents.reqs) != 0 {
		t.Errorf("an unversioned change made %d intakes, %d turns; want it not taken in", len(ds), len(agents.reqs))
	}
	items := documentItems(t, b)
	if len(items) != 1 || !strings.Contains(items[0].Text, "changed without a new version") || items[0].Version != nil {
		t.Errorf("inbox = %+v; want one item saying it changed without a new version", items)
	}
	// Put back as it was, the document is no longer reported.
	publish(t, origin, lookupV19)
	checkNow(t, b)
	if got := onlyFollowed(t, b); got.Unversioned != "" || len(documentItems(t, b)) != 0 {
		t.Errorf("after the text went back: %+v; want nothing reported", got)
	}
}

func TestFollowTakesInTheFirstVersionWhole(t *testing.T) {
	t.Parallel()
	b, agents, origin, _ := followFixture(t)
	ctx := context.Background()
	_, err := b.Follow(ctx, api.FollowRequest{Path: filepath.Join(filepath.Dir(origin), "clone", "docs", "lookup.md"), Name: "orders",
		Epic: "DEV-2", Repo: filepath.Dir(origin)})
	if err != nil {
		t.Fatal(err)
	}
	b.wg.Wait()
	ds, err := b.IntakeDocs(ctx)
	if err != nil || len(ds) != 2 || ds[0].Name != "orders" || ds[0].DeltaFrom != "" {
		t.Fatalf("IntakeDocs = %+v, %v; want orders v1.9 taken in whole", ds, err)
	}
	if len(agents.reqs) != 1 {
		t.Errorf("turns = %d; want its review", len(agents.reqs))
	}
	items := documentItems(t, b)
	if len(items) != 1 || items[0].Version == nil || items[0].Version.Added != 2 || items[0].Version.From != "" {
		t.Errorf("inbox = %+v; want one item for orders' first version", items)
	}
}

func TestFollowRecordsADocumentWithNoVersion(t *testing.T) {
	t.Parallel()
	b, agents, origin, _ := followFixture(t)
	publish(t, origin, strings.Replace(lookupV19, "Version: 1.9\n", "", 1))
	checkNow(t, b)
	if got := onlyFollowed(t, b); !strings.Contains(got.Error, "states no version") {
		t.Errorf("Following = %+v; want the read refused for its missing version", got)
	}
	if ds, _ := b.IntakeDocs(context.Background()); len(ds) != 1 || len(agents.reqs) != 0 {
		t.Errorf("a document with no version made %d intakes, %d turns; want none new", len(ds), len(agents.reqs))
	}
}

func TestFollowRefuses(t *testing.T) {
	t.Parallel()
	b, _, _, f := followFixture(t)
	ctx := context.Background()
	if _, err := b.Follow(ctx, api.FollowRequest{Path: f.Path, Epic: "DEV-1", Repo: f.Repo}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("following lookup twice: %v; want ErrConflict", err)
	}
	plain := filepath.Join(t.TempDir(), "a.md")
	if err := os.WriteFile(plain, []byte(lookupV19), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Follow(ctx, api.FollowRequest{Path: plain, Epic: "DEV-1", Repo: f.Repo}); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("following a file in no repository: %v; want ErrInvalid", err)
	}
	if _, err := b.Follow(ctx, api.FollowRequest{Path: strings.TrimSuffix(f.Path, ".md") + ".pdf", Name: "x", Epic: "DEV-1", Repo: f.Repo}); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("following a pdf: %v; want ErrInvalid", err)
	}
}
