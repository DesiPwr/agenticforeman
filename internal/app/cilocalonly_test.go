package app

import (
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/review"
)

// A repo's local-only checks are the pack's [ci] local_only, then
// its project's, each once; none keeps today's behaviour.
func TestCILocalOnlyIsThePacksThenTheProjects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		pack, project []string
		want          []string
	}{
		{name: "neither"},
		{name: "pack only", pack: []string{"make e2e"}, want: []string{"make e2e"}},
		{name: "project only", project: []string{"npm run e2e"}, want: []string{"npm run e2e"}},
		{name: "both, each once", pack: []string{"make e2e"}, project: []string{"make e2e", "make smoke"}, want: []string{"make e2e", "make smoke"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ciLocalOnly(cli.RunOptions{CILocalOnly: tt.project}, pack.Pack{CI: pack.CI{LocalOnly: tt.pack}})
			if !slices.Equal(got, tt.want) {
				t.Errorf("ciLocalOnly = %q, want %q", got, tt.want)
			}
		})
	}
}

// The run and each lane take the pack's local-only checks with their own,
// and the gate is given them, so QA hears of them.
func TestLocalOnlyChecksReachTheGate(t *testing.T) {
	t.Parallel()
	p := pack.Pack{CI: pack.CI{LocalOnly: []string{"make e2e"}}}
	o := withPackGate(cli.RunOptions{Checks: []string{"make test"}}, p)
	if !slices.Equal(o.CILocalOnly, []string{"make e2e"}) {
		t.Errorf("run options' local-only checks = %q, want the pack's", o.CILocalOnly)
	}
	lo := laneFrom(o, "acme/web", cli.RunOptions{Repo: "/r/web", CILocalOnly: []string{"npm run e2e"}}, p)
	if !slices.Equal(lo.CILocalOnly, []string{"make e2e", "npm run e2e"}) {
		t.Errorf("lane's local-only checks = %q, want the pack's then its project's", lo.CILocalOnly)
	}
	cfg := gateConfig(o, nil, nil, 0, nil)
	if want := []review.Check{{Name: "make e2e", Command: "make e2e"}}; !slices.Equal(cfg.LocalChecks, want) {
		t.Errorf("gate's local checks = %+v, want %+v", cfg.LocalChecks, want)
	}
	if cfg := gateConfig(cli.RunOptions{Checks: []string{"make test"}}, nil, nil, 0, nil); len(cfg.LocalChecks) != 0 {
		t.Errorf("gate's local checks = %+v with none set, want none", cfg.LocalChecks)
	}
}
