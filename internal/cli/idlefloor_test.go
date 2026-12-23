package cli

import (
	"io"
	"slices"
	"testing"
)

// project set sends true and false as such, so cpu_idle_floor_off=false
// can take a floor back to its default.
func TestProjectSetSendsBooleans(t *testing.T) {
	changes, _, err := projectChanges([]string{"cpu_idle_floor_off=false"})
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := changes["cpu_idle_floor_off"].(bool); !ok || v {
		t.Fatalf("cpu_idle_floor_off = %#v, want false", changes["cpu_idle_floor_off"])
	}
}

// --cpu-idle-floor 0 turns the floor off, over a kept project's too; a run
// without the flag says nothing about it.
func TestCPUIdleFloorZeroFlagTurnsItOff(t *testing.T) {
	flags := []string{"--project", "P", "--team", "T", "--github-repo", "o/r"}
	tests := []struct {
		name       string
		args       []string
		off, given bool
	}{
		{"not given", flags, false, false},
		{"zero", append(slices.Clone(flags), "--cpu-idle-floor", "0"), true, false},
		{"a floor", append(slices.Clone(flags), "--cpu-idle-floor", "30"), false, false},
		{"zero over a project", []string{"--use", "afm", "--cpu-idle-floor", "0"}, true, true},
		{"not given over a project", []string{"--use", "afm"}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o, err := parseRun("afm run", tt.args, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if o.CPUIdleFloorOff != tt.off || slices.Contains(o.Given, "CPUIdleFloorOff") != tt.given {
				t.Fatalf("off = %v, given %v; want off %v, given over the project %v", o.CPUIdleFloorOff, o.Given, tt.off, tt.given)
			}
		})
	}
}
