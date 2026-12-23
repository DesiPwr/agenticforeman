package api

import (
	"runtime"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
)

// The settings a person is shown hold the floor in force and say whether it
// is the default: 25 on macOS and none elsewhere, unless the project sets a
// floor, turns it off or sets a load cap.
func TestSettingsInForce(t *testing.T) {
	tests := []struct {
		name        string
		goos        string
		s           Settings
		floor       float64
		isByDefault bool
	}{
		{"macOS, unset", "darwin", Settings{}, 25, true},
		{"Linux, unset", "linux", Settings{}, 0, true},
		{"macOS, turned off", "darwin", Settings{CPUIdleFloorOff: true}, 0, false},
		{"macOS, load cap set", "darwin", Settings{LoadCap: 16}, 0, false},
		{"macOS, floor set", "darwin", Settings{CPUIdleFloor: 10, LoadCap: 16}, 10, false},
		{"Linux, floor set", "linux", Settings{CPUIdleFloor: 10}, 10, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.s.InForce(tt.goos)
			if got.CPUIdleFloor != tt.floor || got.CPUIdleFloorDefault != tt.isByDefault {
				t.Fatalf("in force = %v (default %v), want %v (default %v)",
					got.CPUIdleFloor, got.CPUIdleFloorDefault, tt.floor, tt.isByDefault)
			}
		})
	}
}

// Naming a floor of zero turns it off; cpu_idle_floor_off false takes it
// back to the default; a change to another setting leaves it as it was.
func TestAFloorOfZeroNamedTurnsItOff(t *testing.T) {
	tests := []struct {
		name string
		was  Settings
		body string
		off  bool
	}{
		{"zero", Settings{}, `{"by":"ann","cpu_idle_floor":0}`, true},
		{"a number", Settings{CPUIdleFloorOff: true}, `{"by":"ann","cpu_idle_floor":30}`, false},
		{"back to the default", Settings{CPUIdleFloorOff: true}, `{"by":"ann","cpu_idle_floor_off":false}`, false},
		{"both named", Settings{}, `{"by":"ann","cpu_idle_floor":0,"cpu_idle_floor_off":false}`, false},
		{"another setting", Settings{CPUIdleFloorOff: true}, `{"by":"ann","builders":2}`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := DefaultSettings()
			s.CPUIdleFloorOff = tt.was.CPUIdleFloorOff
			got, _, err := applyUpdate(s, []byte(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			if got.CPUIdleFloorOff != tt.off {
				t.Fatalf("off = %v, want %v", got.CPUIdleFloorOff, tt.off)
			}
		})
	}
}

// A continued run given a floor of zero turns it off.
func TestContinueWithAFloorOfZeroTurnsItOff(t *testing.T) {
	zero := 0.0
	if o := (ContinueOptions{CPUIdleFloor: &zero}).Apply(RunOptions{}); !o.CPUIdleFloorOff {
		t.Fatal("cpu_idle_floor 0 given on continue did not turn the floor off")
	}
}

// GET /projects/{name}/settings shows the floor in force and whether it is
// the default.
func TestSettingsOverHTTPShowTheFloorInForce(t *testing.T) {
	ts := newTestServer(t, &fakeBackend{})
	got := call(t, ts, "GET", "/projects/afm/settings", "")
	want := `"cpu_idle_floor":0,"cpu_idle_floor_off":false,"cpu_idle_floor_default":true`
	if floor, _ := capacity.IdleFloor(runtime.GOOS, 0, false, 0); floor > 0 {
		want = `"cpu_idle_floor":25,"cpu_idle_floor_off":false,"cpu_idle_floor_default":true`
	}
	if !strings.Contains(got.body, want) {
		t.Fatalf("body %s does not contain %s", got.body, want)
	}
}
