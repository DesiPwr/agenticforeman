package app

import (
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

func TestNoChecksSettingsAreTheProjectsOverThePacks(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		pack      pack.CI
		project   cli.RunOptions
		wantGrace time.Duration
		wantAllow bool
	}{
		{name: "neither"},
		{name: "pack only", pack: pack.CI{NoChecksGrace: 20 * time.Minute, AllowNoChecks: true}, wantGrace: 20 * time.Minute, wantAllow: true},
		{name: "project only", project: cli.RunOptions{CINoChecksGrace: 5 * time.Minute, CIAllowNoChecks: true}, wantGrace: 5 * time.Minute, wantAllow: true},
		{name: "project grace over the pack's", pack: pack.CI{NoChecksGrace: 20 * time.Minute},
			project: cli.RunOptions{CINoChecksGrace: 5 * time.Minute}, wantGrace: 5 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			grace, allow := ciNoChecks(tt.project, pack.Pack{CI: tt.pack})
			if grace != tt.wantGrace || allow != tt.wantAllow {
				t.Errorf("ciNoChecks = %v, %v; want %v, %v", grace, allow, tt.wantGrace, tt.wantAllow)
			}
		})
	}
}
