package github

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Every gh call has a timeout of its own, so a gh that never answers fails
// the call instead of holding its caller for ever.
func TestEveryGHCallTimesOut(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	put(t, dir, "hang", "")
	const timeout = 200 * time.Millisecond
	c, err := New(Config{Repo: "o/r", Bin: os.Args[0], Env: fakeEnv(dir), Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"gh pr view": func() error { _, err := c.State(ctx, 1); return err },
		"gh api":     func() error { _, err := c.Pull(ctx, 1); return err },
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			err := call()
			if took := time.Since(start); took > timeout+10*time.Second {
				t.Fatalf("%s took %s with a %s timeout", name, took, timeout)
			}
			if err == nil || !strings.Contains(err.Error(), "timed out after 200ms") {
				t.Fatalf("%s = %v, want a timeout error", name, err)
			}
		})
	}
}

func TestNewDefaultsTheTimeout(t *testing.T) {
	t.Parallel()
	c, err := New(Config{Repo: "o/r"})
	if err != nil || c.timeout != defaultTimeout {
		t.Fatalf("timeout = %v, %v; want %v", c.timeout, err, defaultTimeout)
	}
}

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeDirEnv); dir != "" {
		os.Exit(fakeGH(dir))
	}
	os.Exit(m.Run())
}

func fakeClient(t *testing.T) (*Client, string) {
	t.Helper()
	dir := t.TempDir()
	c, err := New(Config{Repo: "o/r", Bin: os.Args[0], Env: fakeEnv(dir)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c, dir
}

func put(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func calls(t *testing.T, dir string) []ghCall {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "calls.jsonl"))
	if err != nil {
		t.Fatalf("no gh calls recorded: %v", err)
	}
	defer f.Close()
	var out []ghCall
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var c ghCall
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func TestCreate(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	pr, err := c.Create(context.Background(), NewPR{Base: "main", Head: "afm/dev-1-x", Title: "X (DEV-1)", Body: "Closes DEV-1."})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if pr != (PR{Number: 42, URL: "https://github.com/o/r/pull/42"}) {
		t.Errorf("Create = %+v", pr)
	}
	got := calls(t, dir)
	want := []string{"pr", "create", "--repo", "o/r", "--base", "main", "--head", "afm/dev-1-x", "--title", "X (DEV-1)", "--body-file", "-"}
	if len(got) != 1 || !slices.Equal(got[0].Args, want) {
		t.Fatalf("gh calls = %+v\nwant one with %q", got, want)
	}
	if got[0].Stdin != "Closes DEV-1." {
		t.Errorf("body on stdin = %q", got[0].Stdin)
	}
}

func TestCreateOpensADraftWhenAsked(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	pr, err := c.Create(context.Background(), NewPR{Base: "main", Head: "h", Title: "t", Body: "b", Draft: true})
	if err != nil || pr != (PR{Number: 42, URL: "https://github.com/o/r/pull/42", Draft: true}) {
		t.Fatalf("Create = %+v, %v; want draft #42", pr, err)
	}
	want := []string{"pr", "create", "--repo", "o/r", "--base", "main", "--head", "h", "--title", "t", "--body-file", "-", "--draft"}
	if got := calls(t, dir); !slices.Equal(got[0].Args, want) {
		t.Fatalf("args = %q, want %q", got[0].Args, want)
	}
}

// A repo whose GitHub plan has no drafts refuses one with its own message,
// which the caller tells apart to open it ready instead.
func TestADraftWhereDraftsAreNotAvailableIsErrNoDrafts(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "no-drafts", "")
	ctx := context.Background()
	if _, err := c.Create(ctx, NewPR{Base: "main", Head: "h", Title: "t", Body: "b", Draft: true}); !errors.Is(err, ErrNoDrafts) {
		t.Errorf("Create draft err = %v, want ErrNoDrafts", err)
	}
	if err := c.MarkDraft(ctx, 7); !errors.Is(err, ErrNoDrafts) {
		t.Errorf("MarkDraft err = %v, want ErrNoDrafts", err)
	}
	if err := os.Remove(filepath.Join(dir, "no-drafts")); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "create-fail", "")
	if _, err := c.Create(ctx, NewPR{Base: "main", Head: "h", Title: "t", Body: "b", Draft: true}); err == nil || errors.Is(err, ErrNoDrafts) {
		t.Errorf("Create failing otherwise err = %v, want an error that is not ErrNoDrafts", err)
	}
}

func TestMarkReadyAndMarkDraft(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	ctx := context.Background()
	if err := c.MarkReady(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if err := c.MarkDraft(ctx, 7); err != nil {
		t.Fatal(err)
	}
	got := calls(t, dir)
	for i, want := range [][]string{{"pr", "ready", "7", "--repo", "o/r"}, {"pr", "ready", "7", "--repo", "o/r", "--undo"}} {
		if len(got) <= i || !slices.Equal(got[i].Args, want) {
			t.Fatalf("calls = %+v, want %q at %d", got, want, i)
		}
	}
}

func TestCreateFailure(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "create-fail", "")
	_, err := c.Create(context.Background(), NewPR{Base: "main", Head: "h", Title: "t", Body: "b"})
	if err == nil || !strings.Contains(err.Error(), "something went wrong") {
		t.Errorf("err = %v, want gh's message", err)
	}
}

func TestFindOpen(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	ctx := context.Background()

	if _, found, err := c.FindOpen(ctx, "afm/dev-1-x"); err != nil || found {
		t.Fatalf("FindOpen with none open = found %v, err %v", found, err)
	}
	put(t, dir, "list.json", `[{"number":7,"url":"https://github.com/o/r/pull/7","isDraft":true}]`)
	pr, found, err := c.FindOpen(ctx, "afm/dev-1-x")
	if err != nil || !found || pr != (PR{Number: 7, URL: "https://github.com/o/r/pull/7", Draft: true}) {
		t.Fatalf("FindOpen = %+v, %v, %v; want draft PR 7", pr, found, err)
	}
	want := []string{"pr", "list", "--repo", "o/r", "--head", "afm/dev-1-x", "--state", "open", "--json", "number,url,isDraft"}
	if got := calls(t, dir); !slices.Equal(got[1].Args, want) {
		t.Errorf("args = %q, want %q", got[1].Args, want)
	}
}

func TestState(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	ctx := context.Background()
	// Shape captured from gh 2.87.3 for this repo's PR 5.
	put(t, dir, "view-5.json", `{"mergeCommit":{"oid":"815a187f"},"mergedAt":"2026-11-26T05:27:46Z","number":5,`+
		`"state":"MERGED","url":"https://github.com/o/r/pull/5"}`)
	put(t, dir, "view-6.json", `{"mergeCommit":null,"mergedAt":null,"number":6,"state":"OPEN","url":"https://github.com/o/r/pull/6"}`)

	got, err := c.State(ctx, 5)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if got != (Status{State: Merged, MergeCommit: "815a187f", URL: "https://github.com/o/r/pull/5"}) {
		t.Errorf("State(5) = %+v", got)
	}
	if got, err := c.State(ctx, 6); err != nil || got.State != Open {
		t.Errorf("State(6) = %+v, %v; want OPEN", got, err)
	}
	if _, err := c.State(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("State(999) err = %v, want ErrNotFound", err)
	}
}

func TestFindMerged(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	ctx := context.Background()
	put(t, dir, "list.json", `[{"number":114,"url":"https://github.com/o/r/pull/114","title":"feat(ui): decisions (DEV-127)",`+
		`"headRefName":"dev-127-by-hand","baseRefName":"main","mergeCommit":{"oid":"d8028c1"},"mergedBy":{"login":"ann"},"mergedAt":"2026-11-29T05:27:46Z"}]`)
	got, err := c.FindMerged(ctx, "", "DEV-127")
	if err != nil {
		t.Fatal(err)
	}
	want := []MergedPull{{Number: 114, URL: "https://github.com/o/r/pull/114", Title: "feat(ui): decisions (DEV-127)",
		Head: "dev-127-by-hand", Base: "main", MergeCommit: "d8028c1", MergedBy: "ann", MergedAt: time.Date(2026, 11, 29, 5, 27, 46, 0, time.UTC)}}
	if !slices.Equal(got, want) {
		t.Fatalf("FindMerged = %+v, want %+v", got, want)
	}
	if _, err := c.FindMerged(ctx, "afm/dev-127", ""); err != nil {
		t.Fatal(err)
	}
	fields := "number,url,title,headRefName,baseRefName,mergeCommit,mergedBy,mergedAt"
	got2 := calls(t, dir)
	for i, want := range [][]string{
		{"pr", "list", "--repo", "o/r", "--state", "merged", "--limit", "20", "--json", fields, "--search", "DEV-127"},
		{"pr", "list", "--repo", "o/r", "--state", "merged", "--limit", "20", "--json", fields, "--head", "afm/dev-127"},
	} {
		if !slices.Equal(got2[i].Args, want) {
			t.Errorf("call %d args = %q, want %q", i, got2[i].Args, want)
		}
	}
	put(t, dir, "list.json", `not json`)
	if _, err := c.FindMerged(ctx, "", "DEV-127"); err == nil {
		t.Error("FindMerged of bad output succeeded, want an error")
	}
}

func TestNewNeedsARepo(t *testing.T) {
	t.Parallel()
	for _, repo := range []string{"", "noslash", "a/b/c", "/b", "a/"} {
		if _, err := New(Config{Repo: repo}); err == nil {
			t.Errorf("New(%q) succeeded, want an error", repo)
		}
	}
	c, err := New(Config{Repo: "o/r"})
	if err != nil || c.bin != "gh" {
		t.Errorf("New defaults: bin %q, err %v", c.bin, err)
	}
}

func TestGHMissing(t *testing.T) {
	t.Parallel()
	c, err := New(Config{Repo: "o/r", Bin: filepath.Join(t.TempDir(), "no-gh")})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.FindOpen(context.Background(), "x"); err == nil {
		t.Error("FindOpen with no gh succeeded, want an error")
	}
}
