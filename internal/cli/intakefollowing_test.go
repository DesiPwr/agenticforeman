package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

var readAt = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

func (b *apiBackend) Follow(_ context.Context, r api.FollowRequest) (api.Followed, error) {
	at := readAt
	return api.Followed{ID: 4, Path: r.Path, Name: "lookup", Epic: r.Epic, Repo: r.Repo, Latest: "1.9", LatestIntake: 7, ReadAt: &at, CheckedAt: &at},
		b.record("follow %s epic=%s name=%s repo=%s", r.Path, r.Epic, r.Name, r.Repo)
}

func (b *apiBackend) Following(context.Context) ([]api.Followed, error) {
	if b.empty {
		return nil, b.record("following")
	}
	at, later := readAt, readAt.Add(30*time.Minute)
	return []api.Followed{
		{ID: 4, Name: "lookup", Epic: "DEV-1", Path: "/src/product/lookup.md", Latest: "1.10", LatestIntake: 8, ReadAt: &at, CheckedAt: &later,
			Error: "fetch /src/product: could not read from remote"},
		{ID: 5, Name: "roles", Epic: "DEV-2", Path: "/src/product/roles.md", Latest: "1.8", ReadAt: &at, CheckedAt: &at, Unversioned: "1.8"},
		{ID: 6, Name: "orders", Epic: "DEV-3", Path: "/src/product/orders.md"},
	}, b.record("following")
}

func TestIntakeFollowCommands(t *testing.T) {
	doc := filepath.Join(t.TempDir(), "lookup.md")
	repo := t.TempDir()
	tests := []struct {
		name     string
		args     []string
		empty    bool
		wantCall string
		wantOut  []string
	}{
		{name: "follow", args: []string{"intake", "follow", doc, "--epic", "DEV-1", "--repo", repo},
			wantCall: "follow " + doc + " epic=DEV-1 name= repo=" + repo,
			wantOut:  []string{"Following lookup for DEV-1", "v1.9 is the latest taken in (intake 7)", "afm intake following"}},
		{name: "follow with a name", args: []string{"intake", "follow", "--name", "orbit-lookup", "--epic", "DEV-1", "--repo", repo, doc},
			wantCall: "follow " + doc + " epic=DEV-1 name=orbit-lookup repo=" + repo},
		{name: "following", args: []string{"intake", "following"}, wantCall: "following",
			wantOut: []string{"NAME", "LATEST", "LAST READ", "lookup", "1.10", readAt.Local().Format(time.DateTime),
				"read failed at " + readAt.Add(30*time.Minute).Local().Format(time.DateTime) + ": fetch /src/product: could not read from remote",
				"changed without a new version (still says v1.8); not taken in", "orders", "never"}},
		{name: "following none", args: []string{"intake", "following"}, empty: true, wantCall: "following",
			wantOut: []string{"No documents followed yet."}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &apiBackend{empty: tt.empty}
			a, stdout, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if got := b.lastCall(); got != tt.wantCall {
				t.Errorf("call = %q, want %q", got, tt.wantCall)
			}
			for _, want := range tt.wantOut {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, stdout)
				}
			}
		})
	}
}

func TestIntakeFollowUsage(t *testing.T) {
	for _, args := range [][]string{
		{"intake", "follow"},
		{"intake", "follow", "lookup.md", "--epic", "DEV-1"},
		{"intake", "follow", "lookup.md", "--repo", "/r"},
		{"intake", "follow", "a.md", "b.md", "--epic", "DEV-1", "--repo", "/r"},
		{"intake", "following", "extra"},
	} {
		b := &apiBackend{}
		a, _, stderr := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitUsage {
			t.Errorf("%v: exit %d, want usage: %s", args, code, stderr)
		}
		if b.lastCall() != "" {
			t.Errorf("%v: called %q", args, b.lastCall())
		}
	}
}
