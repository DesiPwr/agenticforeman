package app

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

const afmOrigin = "git@github-personal:DesiPwr/agenticforeman.git"

// wantWrongRemote fails t unless err refuses a clone of afm for
// acme/core-services, naming both.
func wantWrongRemote(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrRefused) || !errors.Is(err, github.ErrWrongRemote) {
		t.Fatalf("err = %v, want a refusal for the wrong remote", err)
	}
	for _, want := range []string{"acme/core-services", "DesiPwr/agenticforeman"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}

// Planning a ticket for another repo from the afm checkout is refused
// before any run is recorded or agent runs.
func TestMakePlanRefusesACloneOfAnotherRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q")
	gitIn(t, repo, "remote", "add", "origin", afmOrigin)
	o := planOptsOn(t, t.TempDir(), "main")
	o.Repo, o.GitHubRepo = repo, "acme/core-services"
	rt := &scriptedRunner{}
	var out bytes.Buffer
	_, _, err := makePlan(ctx, st, o, planNames{}, oneTicket(), rt, &out)
	wantWrongRemote(t, err)
	if runs, err := st.AllRuns(ctx); err != nil || len(runs) != 0 {
		t.Errorf("runs = %v (%v), want none recorded", runs, err)
	}
}

// A run's repo is checked before its worktrees are made, even when its
// approved plan already recorded the base.
func TestRunBaseRefusesACloneOfAnotherRepo(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q")
	gitIn(t, repo, "remote", "add", "origin", afmOrigin)
	_, err := runBase(context.Background(), "acme/core-services", repo, "origin", "", "main")
	wantWrongRemote(t, err)
}
