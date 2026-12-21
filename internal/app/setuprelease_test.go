package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// A proven server more than one release behind the latest servers is
// reported with the command that would update it; one release behind is
// the channel working as meant.
func TestSetupCheckReportsAProvenServerFallingBehind(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, proven, latest string
		wantState            setup.State
	}{
		{name: "six behind", proven: "v0.1.108", latest: "v0.1.114", wantState: setup.Missing},
		{name: "one behind", proven: "v0.1.113", latest: "v0.1.114", wantState: setup.Done},
		{name: "level", proven: "v0.1.114", latest: "v0.1.114", wantState: setup.Done},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := setupDepsFor(t, nil)
			writeServers(t, d.home, "[servers.me]\naddr = \"127.0.0.1:7765\"\nbin = \"~/me/afm\"\n"+
				"[servers.team]\naddr = \"127.0.0.1:7766\"\nbin = \"~/team/afm\"\nchannel = \"proven\"\n")
			versions := map[string]string{filepath.Join(d.home, "me/afm"): tt.latest, filepath.Join(d.home, "team/afm"): tt.proven}
			d.binVersion = func(_ context.Context, path string) string { return versions[path] }
			r, err := walkSetup(t.Context(), cli.SetupOptions{Server: "team", Check: true}, d)
			if err != nil {
				t.Fatalf("walkSetup: %v", err)
			}
			it := itemNamed(t, r, "within one release")
			if it.State != tt.wantState {
				t.Fatalf("item = %+v, want %s", it, tt.wantState)
			}
			if tt.wantState == setup.Missing &&
				(!strings.Contains(it.Fix, "afm self-update --server team") || !strings.Contains(it.Fix, "6 releases behind me's v0.1.114")) {
				t.Errorf("fix = %q, want how far behind and the command that updates it", it.Fix)
			}
		})
	}
}

// A server on the latest channel has no such row.
func TestSetupCheckHasNoReleaseRowForALatestServer(t *testing.T) {
	t.Parallel()
	d := setupDepsFor(t, nil)
	writeServers(t, d.home, "[servers.me]\naddr = \"127.0.0.1:7765\"\n")
	r, err := walkSetup(t.Context(), cli.SetupOptions{Server: "me", Check: true}, d)
	if err != nil {
		t.Fatalf("walkSetup: %v", err)
	}
	for _, it := range r.Items {
		if strings.Contains(it.Name, "within one release") {
			t.Errorf("item %+v for a latest server", it)
		}
	}
}
