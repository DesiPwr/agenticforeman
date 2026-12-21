package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
)

func (b *apiBackend) IntakeDraft(_ context.Context, id int64, r api.IntakeDraftRequest) (api.IntakeDraft, error) {
	if b.started != "" {
		return api.IntakeDraft{ID: id, Dir: "/afm/intake/3", Started: b.started}, b.record("intake draft %d repo=%s pack=%s", id, r.Repo, r.Pack)
	}
	return api.IntakeDraft{ID: id, Dir: "/afm/intake/3",
		Questions: intake.Questions{Questions: []intake.Question{{ID: "Q1", Question: "Round half up?", Owner: "product", Options: []string{"Up", "Even"}, Recommended: 1}}},
		Drafts:    intake.Drafts{Tickets: []intake.DraftTicket{{ID: "T1", Title: "Money type", Kind: "foundation", Repo: "api", Size: "S"}}},
		Ledger:    intake.Ledger{Clauses: []intake.LedgerEntry{{Clause: "c1", Status: intake.Carried}, {Clause: "c2", Status: intake.Deferred}}},
		Uncarried: []string{"c3"},
	}, b.record("intake draft %d repo=%s pack=%s", id, r.Repo, r.Pack)
}

func TestIntakeDraftCommand(t *testing.T) {
	repo := t.TempDir()
	b := &apiBackend{}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"intake", "draft", "3", "--repo", repo, "--pack", "/packs/team"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if want := fmt.Sprintf("intake draft 3 repo=%s pack=/packs/team", repo); b.lastCall() != want {
		t.Errorf("call = %q, want %q", b.lastCall(), want)
	}
	for _, want := range []string{"Q1", "Round half up?", "product", "T1 [foundation, api, S] Money type", "1 carried", "1 deferred",
		"1 uncarried", "Intake 3 cannot move on while 1 clause is uncarried: c3", "afm intake show 3 --ledger", "/afm/intake/3"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
	// The repo is sent as an absolute path, since the server runs elsewhere.
	b = &apiBackend{}
	a, _, _ = apiApp(t, b)
	if code := a.Run(context.Background(), []string{"intake", "draft", "3", "--repo", "."}); code != exitOK || !strings.Contains(b.lastCall(), "repo=/") {
		t.Errorf("exit %d, call %q; want an absolute repo", code, b.lastCall())
	}
	// With no repo the server uses the one the intake recorded.
	b = &apiBackend{}
	a, _, _ = apiApp(t, b)
	if code := a.Run(context.Background(), []string{"intake", "draft", "3"}); code != exitOK || b.lastCall() != "intake draft 3 repo= pack=" {
		t.Errorf("exit %d, call %q; want the draft sent with no repo", code, b.lastCall())
	}
}

func TestIntakeDraftUsage(t *testing.T) {
	for _, args := range [][]string{
		{"intake", "draft"},
		{"intake", "draft", "x", "--repo", "/r"},
		{"intake", "draft", "3", "4", "--repo", "/r"},
	} {
		b := &apiBackend{}
		a, _, stderr := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitUsage || b.lastCall() != "" {
			t.Errorf("%v: exit %d, call %q, want usage: %s", args, code, b.lastCall(), stderr)
		}
	}
}

func TestIntakeDraftFailure(t *testing.T) {
	b := &apiBackend{err: fmt.Errorf("%w: drafts.json: tickets[0]: no \"repo\"", api.ErrInvalid)}
	a, _, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"intake", "draft", "3", "--repo", filepath.Clean("/r")}); code != exitFailed ||
		!strings.Contains(stderr.String(), `no \"repo\"`) && !strings.Contains(stderr.String(), `no "repo"`) {
		t.Errorf("exit %d, %s; want the missing field named", code, stderr)
	}
}
