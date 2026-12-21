package release

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProvenRelease(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	day := now.Add(-25 * time.Hour)
	good := Trial{Server: "me", Version: "v0.1.114", Since: day, Finished: 1}
	tests := []struct {
		name    string
		trials  []Trial
		want    string
		wantErr []string
	}{
		{name: "every condition met", trials: []Trial{good}, want: "v0.1.114"},
		{
			name:    "taken under 24 hours ago",
			trials:  []Trial{{Server: "me", Version: "v0.1.114", Since: now.Add(-3 * time.Hour), Finished: 1}},
			wantErr: []string{"me has run v0.1.114 for 3h0m0s, not yet 24h0m0s"},
		},
		{
			name:    "no run finished",
			trials:  []Trial{{Server: "me", Version: "v0.1.114", Since: day}},
			wantErr: []string{"no run on me has finished since it took v0.1.114"},
		},
		{
			name:    "a run ended stalled or with an afm error",
			trials:  []Trial{{Server: "me", Version: "v0.1.114", Since: day, Finished: 3, Failed: 1}},
			wantErr: []string{"1 run on me ended stalled or with an afm error since it took v0.1.114"},
		},
		{
			name:    "the latest server could not be asked",
			trials:  []Trial{{Server: "me", Err: errors.New("no answer at 127.0.0.1:7765")}},
			wantErr: []string{"could not ask me how its release has done: no answer at 127.0.0.1:7765"},
		},
		{name: "no latest server", wantErr: []string{"no server on the latest channel"}},
		{
			name: "the newest release that passed wins",
			trials: []Trial{
				{Server: "a", Version: "v0.1.115", Since: now.Add(-time.Hour), Finished: 1},
				good,
				{Server: "b", Version: "v0.1.110", Since: day, Finished: 2},
			},
			want: "v0.1.114",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ProvenRelease(tt.trials, now)
			checkProven(t, got, err, tt.want, tt.wantErr)
		})
	}
}

// checkProven checks ProvenRelease gave want, or, with wantErr, refused
// saying each of it.
func checkProven(t *testing.T, got string, err error, want string, wantErr []string) {
	t.Helper()
	if wantErr == nil {
		if err != nil || got != want {
			t.Fatalf("ProvenRelease = %q, %v; want %q", got, err, want)
		}
		return
	}
	if !errors.Is(err, ErrNotProven) {
		t.Fatalf("ProvenRelease = %q, %v; want ErrNotProven", got, err)
	}
	for _, w := range wantErr {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("err = %v, want it to say %q", err, w)
		}
	}
}

func TestBehind(t *testing.T) {
	tests := []struct {
		newer, older string
		want         int
	}{
		{"v0.1.114", "v0.1.114", 0},
		{"v0.1.114", "v0.1.113", 1},
		{"v0.1.114", "v0.1.108", 6},
		{"v0.1.108", "v0.1.114", 0},
		{"v0.2.0", "v0.1.120", 1},
		{"v0.2.3", "v0.1.120", 4},
		{"v0.1.114", "devel", 2},
	}
	for _, tt := range tests {
		if got := Behind(tt.newer, tt.older); got != tt.want {
			t.Errorf("Behind(%s, %s) = %d, want %d", tt.newer, tt.older, got, tt.want)
		}
	}
}

// A proven server installs the tag it was given, not the newest one, into
// its own binary; another server's binary beside it is left as it was.
func TestUpdateToInstallsTheTagItIsGiven(t *testing.T) {
	f := newFixture(t)
	write(t, f.ghDir, "runs-"+f.tags["v0.1.0"]+".json", passed)
	other := filepath.Join(filepath.Dir(f.install), "other-afm")
	write(t, filepath.Dir(other), "other-afm", "the other server's afm")
	defer func() {
		if b, err := os.ReadFile(other); err != nil || string(b) != "the other server's afm" {
			t.Errorf("the other server's binary = %q, %v; want it untouched", b, err)
		}
	}()

	out, err := f.updater(t).UpdateTo(context.Background(), "", "v0.1.0")
	if err != nil {
		t.Fatalf("UpdateTo: %v", err)
	}
	if !out.Installed || out.To != "v0.1.0" {
		t.Errorf("outcome = %+v, want v0.1.0 installed", out)
	}
	if got := installedVersion(t, f.install); !strings.HasPrefix(got, "afm v0.1.0\n") {
		t.Errorf("installed binary says %q, want afm v0.1.0", got)
	}
}

func TestUpdateToRefuses(t *testing.T) {
	f := newFixture(t)
	if _, err := f.updater(t).UpdateTo(context.Background(), "v0.1.0", "v0.9.0"); err == nil || !strings.Contains(err.Error(), "no tag v0.9.0") {
		t.Errorf("UpdateTo a missing tag = %v, want it to say so", err)
	}
	out, err := f.updater(t).UpdateTo(context.Background(), "v0.2.0", "v0.1.0")
	if err != nil || out.Installed {
		t.Errorf("UpdateTo an older tag = %+v, %v; want nothing installed", out, err)
	}
	if _, err := os.Stat(f.install); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a binary was installed: %v", err)
	}
}
