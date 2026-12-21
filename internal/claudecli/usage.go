package claudecli

import (
	"maps"
	"slices"
	"strings"
	"time"
)

// rejectedWindow is the window afm adds when the plan refuses a turn.
const rejectedWindow = "rejected"

// window is one plan usage window (five-hour, seven-day and so on) as the CLI
// last reported it.
type window struct {
	used     float64
	resetsAt time.Time
}

// usageWindows holds the latest report per window. A window stops counting
// once its reset time passes; without that, a run that stopped starting
// agents would never see usage fall and would stay stopped.
type usageWindows map[string]window

func (u usageWindows) merge(from usageWindows) {
	for name, w := range from {
		u[name] = w
	}
}

// reject records that the plan refused a turn. The CLI did not say which
// window was full, so assume full until the soonest known reset, or an hour.
func (u usageWindows) reject(now time.Time) {
	until := now.Add(time.Hour)
	for _, w := range u {
		if w.resetsAt.After(now) && w.resetsAt.Before(until) {
			until = w.resetsAt
		}
	}
	u[rejectedWindow] = window{used: 1, resetsAt: until}
}

// current is the highest usage among windows that have not reset.
func (u usageWindows) current(now time.Time) float64 {
	highest := 0.0
	for _, w := range u {
		if w.resetsAt.After(now) && w.used > highest {
			highest = w.used
		}
	}
	return highest
}

// weekly is the highest seven-day window that has not reset. The CLI names
// them seven_day, and a per-model one with that prefix.
func (u usageWindows) weekly(now time.Time) float64 {
	highest := 0.0
	for name, w := range u {
		if strings.HasPrefix(name, "seven_day") && w.resetsAt.After(now) && w.used > highest {
			highest = w.used
		}
	}
	return highest
}

// UsageWindow is one plan usage window as a turn last reported it. Used is
// 0 to 1.
type UsageWindow struct {
	Name     string
	Used     float64
	ResetsAt time.Time
}

// list is every window the CLI reported, by name. The window reject adds is
// afm's guess, not the CLI's report, so it is left out.
func (u usageWindows) list() []UsageWindow {
	out := []UsageWindow{}
	for _, name := range slices.Sorted(maps.Keys(u)) {
		if name != rejectedWindow {
			out = append(out, UsageWindow{Name: name, Used: u[name].used, ResetsAt: u[name].resetsAt})
		}
	}
	return out
}

// highest is the highest usage reported, reset or not.
func (u usageWindows) highest() float64 {
	highest := 0.0
	for _, w := range u {
		if w.used > highest {
			highest = w.used
		}
	}
	return highest
}
