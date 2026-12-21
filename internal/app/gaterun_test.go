package app

import (
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// The pack's gate run settings reach the run, each lane and the gate.
func TestGateRunSettingsGoFromThePackToTheGate(t *testing.T) {
	t.Parallel()
	var p pack.Pack
	p.Review = pack.Review{GateSkill: "team:review", GateRanArg: "--ran-checks", GateNotesArg: "--notes", GateWithQA: true,
		GateTimeCap: 40 * time.Minute, GateSkipsQA: true}
	o := withPackGate(cli.RunOptions{Checks: []string{"make test"}}, p)
	lo := withRunSettings(o, cli.RunOptions{Base: "main"})
	cfg := gateConfig(lo, nil, nil, 0, nil)
	if cfg.GateRanArg != "--ran-checks" || cfg.GateNotesArg != "--notes" || !cfg.GateWithQA || cfg.GateTimeCap != 40*time.Minute || !cfg.GateSkipsQA {
		t.Errorf("gate config = %+v, want the pack's gate run settings", cfg)
	}
	// Left out, the gate runs as before.
	none := gateConfig(withRunSettings(withPackGate(cli.RunOptions{}, pack.Pack{}), cli.RunOptions{Checks: []string{"make test"}}), nil, nil, 0, nil)
	if none.GateRanArg != "" || none.GateNotesArg != "" || none.GateWithQA || none.GateTimeCap != 0 || none.GateSkipsQA {
		t.Errorf("gate config with no settings = %+v", none)
	}
}
