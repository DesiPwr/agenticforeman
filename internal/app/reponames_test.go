package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// prepare does everything a run needs before it builds, as the server
// does, against a GitHub that answers nothing: these tests never reach
// the real one.
func prepare(ctx context.Context, o cli.RunOptions, p pack.Pack, getenv func(string) string, home string) (store.Run, buildFunc, error) {
	return prepareLogged(ctx, o, p, getenv, home, namePool(nil), nil, nil, nil, slog.New(slog.NewTextHandler(os.Stderr, nil)))
}

// namePool is a GitHub whose repositories are spelt as names says, keyed
// by the name in lowercase; any other repository is unknown.
func namePool(names map[string]string) *github.Pool {
	exec := func(_ context.Context, _ string, args []string) (string, string, error) {
		path := args[len(args)-1]
		name, ok := names[strings.ToLower(strings.TrimPrefix(path, "repos/"))]
		if !ok {
			return "HTTP/2.0 404 Not Found\n\n{\"message\":\"Not Found\"}", "", errors.New("gh: Not Found (HTTP 404)")
		}
		return "HTTP/2.0 200 OK\n\n{\"full_name\":\"" + name + "\"}", "", nil
	}
	return github.NewPool(github.Config{Exec: exec})
}

// A run can hold a repo in lowercase, as its pack typed it, while its
// tickets name it as GitHub does. A run that starts asks GitHub how each
// of its repos is spelt and keeps that spelling, on the run, on the rows
// its plan already wrote, and in the options it builds with.
func TestARunKeepsGitHubsSpellingOfItsRepos(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	r, err := st.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "n", State: store.RunPlanned, Repo: "globex-corp/globex-web"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "XY-1", State: "queued"}); err != nil {
		t.Fatal(err)
	}
	gh := namePool(map[string]string{
		"globex-corp/globex-web": "Globex-Corp/globex-web",
		"globex-corp/api":        "Globex-Corp/API",
	})
	o := cli.RunOptions{GitHubRepo: "globex-corp/globex-web"}
	lanes := []cli.RunOptions{{GitHubRepo: "globex-corp/api"}, {GitHubRepo: "o/gone"}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	o, lanes = spellRepos(ctx, st, gh, o, lanes, log)
	if o.GitHubRepo != "Globex-Corp/globex-web" || lanes[0].GitHubRepo != "Globex-Corp/API" {
		t.Errorf("repos = %q, %q; want GitHub's spellings", o.GitHubRepo, lanes[0].GitHubRepo)
	}
	// A repo GitHub cannot be asked about keeps the name it was given.
	if lanes[1].GitHubRepo != "o/gone" {
		t.Errorf("unknown repo = %q, want o/gone kept", lanes[1].GitHubRepo)
	}
	if got, _ := st.GetRun(ctx, r.ID); got.Repo != "Globex-Corp/globex-web" {
		t.Errorf("run repo = %q, want GitHub's spelling", got.Repo)
	}
	if got, _ := st.GetTicket(ctx, r.ID, "XY-1"); got.Repo != "Globex-Corp/globex-web" {
		t.Errorf("ticket repo = %q, want GitHub's spelling", got.Repo)
	}
}

// A repository GitHub answers under another name, as for one renamed, is
// a different repo to afm: its name is kept, never replaced.
func TestARenamedRepoKeepsItsName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	gh := namePool(map[string]string{"o/old": "o/new"})
	o, _ := spellRepos(ctx, st, gh, cli.RunOptions{GitHubRepo: "o/old"}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if o.GitHubRepo != "o/old" {
		t.Errorf("repo = %q, want o/old kept", o.GitHubRepo)
	}
}
