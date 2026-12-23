package ship

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

func TestPublishRefusesABranchWithNoFileChangedOnlyWhenItHasNoPullRequest(t *testing.T) {
	tests := []struct {
		name      string
		same      bool
		readErr   error
		open      bool
		wantNone  bool
		wantErr   string
		wantPRs   int
		wantPushs int
	}{
		{name: "no file changed", same: true, wantNone: true, wantErr: "changes no file"},
		{name: "files changed", wantPRs: 1, wantPushs: 1},
		{name: "already open", same: true, open: true, wantPushs: 1},
		{name: "change unreadable", readErr: errors.New("bad revision"), wantErr: "bad revision"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, tr, host, pushes := setup(t)
			p.cfg.Unchanged = func(context.Context, string, string) ([]string, bool, error) {
				return []string{"chore: ran it"}, tt.same, tt.readErr
			}
			if tt.open {
				host.open[work.Branch] = github.PR{Number: 3, Draft: true}
			}
			_, err := p.Publish(context.Background(), ticket, work)
			checkRefusal(t, err, tt.wantErr, tt.wantNone)
			if len(host.created) != tt.wantPRs || len(*pushes) != tt.wantPushs {
				t.Errorf("created %d and pushed %d, want %d and %d", len(host.created), len(*pushes), tt.wantPRs, tt.wantPushs)
			}
			if tt.wantErr != "" && len(tr.moves) != 0 {
				t.Errorf("moves = %v, want none", tr.moves)
			}
		})
	}
}

// checkRefusal checks Publish's error holds want, none for none, and is a
// NoChange of work's branch when isNone says so.
func checkRefusal(t *testing.T, err error, want string, isNone bool) {
	t.Helper()
	if got := errText(err); !strings.Contains(got, want) || (want == "") != (err == nil) {
		t.Fatalf("Publish = %v, want %q", err, want)
	}
	var none *NoChange
	if got := errors.As(err, &none); got != isNone {
		t.Fatalf("Publish = %v, want a NoChange: %v", err, isNone)
	}
	if none != nil && (none.Branch != work.Branch || none.Summary != work.Summary || !slices.Equal(none.Commits, []string{"chore: ran it"})) {
		t.Errorf("NoChange = %+v", none)
	}
}

func TestRecordNoChangeKeepsTheCommentWithinATrackersLimit(t *testing.T) {
	p, tr, _, _ := setup(t)
	n := &NoChange{Summary: "ran it", Commits: []string{strings.Repeat("é", maxRecord)}}
	if err := p.RecordNoChange(context.Background(), "DEV-27", n); err != nil {
		t.Fatalf("RecordNoChange: %v", err)
	}
	got := strings.TrimPrefix(tr.comments[0], "DEV-27: ")
	if len(got) > maxRecord || !utf8.ValidString(got) || !strings.HasSuffix(got, "(cut short)") {
		t.Errorf("comment is %d bytes, valid %v, ending %q", len(got), utf8.ValidString(got), got[len(got)-20:])
	}
}

// A ticket finished with no pull request is moved as a merged one, with no
// comment naming a merge.
func TestFinishMergeOfNoChangeMovesWithoutAComment(t *testing.T) {
	p, tr, _, _ := setup(t)
	if err := p.FinishMerge(context.Background(), Unmoved{Merged: Merged{Key: "DEV-27"}, NoChange: true}); err != nil {
		t.Fatalf("FinishMerge: %v", err)
	}
	if !slices.Equal(tr.moves, []string{"DEV-27>Done"}) || len(tr.comments) != 0 {
		t.Errorf("moves = %v, comments = %v", tr.moves, tr.comments)
	}
}

func TestGitUnchangedReadsWhetherAnyFileDiffers(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	commitFile(t, dir, "README.md", "chore: start")
	gitIn(t, dir, "checkout", "-q", "-b", "afm/xy-1")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "chore: first run\n\nfixed 2 rows")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "chore: second run")
	gitIn(t, dir, "checkout", "-q", "main")
	commitFile(t, dir, "later.go", "feat: on main since")
	gitIn(t, dir, "checkout", "-q", "afm/xy-1")

	read := GitUnchanged("main")
	commits, same, err := read(context.Background(), dir, "HEAD")
	if err != nil || !same {
		t.Fatalf("GitUnchanged = %v, %v; want unchanged", same, err)
	}
	if want := []string{"chore: first run\n\nfixed 2 rows", "chore: second run"}; !slices.Equal(commits, want) {
		t.Errorf("commits = %q, want %q", commits, want)
	}
	commitFile(t, dir, "fix.go", "fix: a file")
	if _, same, err := read(context.Background(), dir, "HEAD"); err != nil || same {
		t.Errorf("with a file changed: %v, %v; want changed", same, err)
	}
	if _, _, err := read(context.Background(), dir, "-x"); err == nil {
		t.Error("an option-like head: want an error")
	}
	if _, _, err := GitUnchanged("nope")(context.Background(), dir, "HEAD"); err == nil {
		t.Error("an unknown base: want an error")
	}
}
