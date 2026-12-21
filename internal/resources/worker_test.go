package resources

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

func TestParsePmset(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, out, power string
		battery          int
	}{
		{"laptop on mains", "Now drawing from 'AC Power'\n -InternalBattery-0 (id=4653155)\t87%; charged; 0:00 remaining present: true\n",
			workerproto.PowerMains, 87},
		{"laptop on battery", "Now drawing from 'Battery Power'\n -InternalBattery-0 (id=4653155)\t64%; discharging; 3:10 remaining present: true\n",
			workerproto.PowerBattery, 64},
		{"desktop", "Now drawing from 'AC Power'\n", workerproto.PowerMains, -1},
		{"nonsense", "what\n", workerproto.PowerUnknown, -1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			power, battery := parsePmset(tt.out)
			if power != tt.power || battery != tt.battery {
				t.Errorf("parsePmset = %s, %d; want %s, %d", power, battery, tt.power, tt.battery)
			}
		})
	}
}

func TestPowerSupplyOnLinux(t *testing.T) {
	t.Parallel()
	write := func(t *testing.T, dir, name string, files map[string]string) {
		t.Helper()
		d := filepath.Join(dir, name)
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
		for f, v := range files {
			if err := os.WriteFile(filepath.Join(d, f), []byte(v+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tt := range []struct {
		name    string
		online  string
		power   string
		battery int
	}{{"plugged in", "1", workerproto.PowerMains, 55}, {"unplugged", "0", workerproto.PowerBattery, 55}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			write(t, dir, "AC", map[string]string{"type": "Mains", "online": tt.online})
			write(t, dir, "BAT0", map[string]string{"type": "Battery", "capacity": "55"})
			power, battery := powerSupply(dir)
			if power != tt.power || battery != tt.battery {
				t.Errorf("powerSupply = %s, %d; want %s, %d", power, battery, tt.power, tt.battery)
			}
		})
	}
	if power, battery := powerSupply(t.TempDir()); power != workerproto.PowerUnknown || battery != -1 {
		t.Errorf("no supplies = %s, %d; want unknown", power, battery)
	}
}

func TestPowerFallsBackToUnknown(t *testing.T) {
	t.Parallel()
	fail := func(context.Context, string, ...string) (string, error) { return "", errors.New("no pmset") }
	if got, battery := powerOn(context.Background(), "darwin", fail, ""); got != workerproto.PowerUnknown || battery != -1 {
		t.Errorf("power with pmset failing = %s, %d; want unknown", got, battery)
	}
	if got, _ := powerOn(context.Background(), "plan9", fail, ""); got != workerproto.PowerUnknown {
		t.Errorf("power elsewhere = %s; want unknown", got)
	}
	pmset := func(context.Context, string, ...string) (string, error) {
		return "Now drawing from 'Battery Power'\n", nil
	}
	if got, _ := powerOn(context.Background(), "darwin", pmset, ""); got != workerproto.PowerBattery {
		t.Errorf("power on a Mac = %s; want battery from pmset", got)
	}
	if got, _ := powerOn(context.Background(), "linux", fail, t.TempDir()); got != workerproto.PowerUnknown {
		t.Errorf("power on Linux with no supplies = %s; want unknown", got)
	}
	if got, _ := Power(context.Background()); got == "" {
		t.Error("Power said nothing")
	}
}

// a worker reports each agent's and stack's share by afm's own
// names, in MiB, heaviest first.
func TestShares(t *testing.T) {
	t.Parallel()
	s := Sample{
		Agents: []AgentUsage{
			{Agent: "builder-1", Ticket: "DEV-1", Usage: Usage{CPUPercent: 30, MemoryBytes: 300 << 20}},
			{Agent: "builder-2", Ticket: "DEV-2", Usage: Usage{CPUPercent: 10, MemoryBytes: 500 << 20}},
		},
		Tickets: []TicketUsage{
			{Ticket: "DEV-1", Stack: Usage{CPUPercent: 80, MemoryBytes: 900 << 20}},
			{Ticket: "DEV-2"}, // no stack
		},
	}
	agents, stacks := Shares(s)
	wantAgents := []workerproto.Share{{Name: "builder-2", CPUPercent: 10, MemoryMB: 500}, {Name: "builder-1", CPUPercent: 30, MemoryMB: 300}}
	if !slices.Equal(agents, wantAgents) {
		t.Errorf("agents = %+v; want %+v", agents, wantAgents)
	}
	if want := []workerproto.Share{{Name: "DEV-1", CPUPercent: 80, MemoryMB: 900}}; !slices.Equal(stacks, want) {
		t.Errorf("stacks = %+v; want %+v", stacks, want)
	}
	if a, st := Shares(Sample{}); a == nil || st == nil {
		t.Error("no agents or stacks must be empty lists, not null")
	}
}
