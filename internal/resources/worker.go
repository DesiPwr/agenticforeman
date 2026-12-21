package resources

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// Power is what the machine runs on, mains or battery, and the battery's
// charge in percent, -1 when it has none or it could not be read
// . Only these two figures are read.
func Power(ctx context.Context) (power string, batteryPercent int) {
	return powerOn(ctx, goruntime.GOOS, runCommand, "/sys/class/power_supply")
}

// powerOn is Power on goos, running commands with run and reading Linux's
// supplies under sysfs.
func powerOn(ctx context.Context, goos string, run runFunc, sysfs string) (string, int) {
	switch goos {
	case "darwin":
		out, err := run(ctx, "pmset", "-g", "batt")
		if err != nil {
			return workerproto.PowerUnknown, -1
		}
		return parsePmset(out)
	case "linux":
		return powerSupply(sysfs)
	}
	return workerproto.PowerUnknown, -1
}

var batteryPercent = regexp.MustCompile(`\t(\d+)%;`)

// parsePmset reads pmset -g batt: the source it draws from, and the
// internal battery's charge when it has one.
func parsePmset(out string) (string, int) {
	power := workerproto.PowerUnknown
	switch {
	case strings.Contains(out, "'AC Power'"):
		power = workerproto.PowerMains
	case strings.Contains(out, "'Battery Power'"):
		power = workerproto.PowerBattery
	}
	battery := -1
	if m := batteryPercent.FindStringSubmatch(out); m != nil {
		battery, _ = strconv.Atoi(m[1])
	}
	return power, battery
}

// powerSupply reads Linux's power supplies under dir: mains when a mains
// supply is online, battery when there is a battery and none is.
func powerSupply(dir string) (string, int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return workerproto.PowerUnknown, -1
	}
	read := func(name, file string) string {
		b, err := os.ReadFile(filepath.Join(dir, name, file)) //nolint:gosec // G304: sysfs, under afm's own path
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	mains, online, battery := false, false, -1
	for _, e := range entries {
		switch read(e.Name(), "type") {
		case "Mains":
			mains = true
			online = online || read(e.Name(), "online") == "1"
		case "Battery":
			if n, err := strconv.Atoi(read(e.Name(), "capacity")); err == nil {
				battery = n
			}
		}
	}
	switch {
	case online:
		return workerproto.PowerMains, battery
	case battery >= 0:
		return workerproto.PowerBattery, battery
	case mains:
		return workerproto.PowerUnknown, battery
	}
	return workerproto.PowerUnknown, -1
}

// Shares are a sample's agents and stacks as a worker reports them: afm's
// own names, CPU and memory in MiB, heaviest memory first. A ticket with
// no stack has no stack share. Neither is ever nil.
func Shares(s Sample) (agents, stacks []workerproto.Share) {
	agents, stacks = []workerproto.Share{}, []workerproto.Share{}
	for _, a := range s.Agents {
		agents = append(agents, share(a.Agent, a.Usage))
	}
	for _, t := range s.Tickets {
		if t.Stack == (Usage{}) {
			continue
		}
		stacks = append(stacks, share(t.Ticket, t.Stack))
	}
	byMemory := func(a, b workerproto.Share) int {
		return cmp.Or(cmp.Compare(b.MemoryMB, a.MemoryMB), cmp.Compare(a.Name, b.Name))
	}
	slices.SortFunc(agents, byMemory)
	slices.SortFunc(stacks, byMemory)
	return agents, stacks
}

func share(name string, u Usage) workerproto.Share {
	return workerproto.Share{Name: name, CPUPercent: u.CPUPercent, MemoryMB: int(u.MemoryBytes >> 20)}
}
