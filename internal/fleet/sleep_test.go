package fleet

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The lid reading says the machine sleeps only when the lid is shut and
// shutting it sleeps the machine (no external display keeps it awake).
func TestLidClosedSleeps(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		out  string
		want bool
	}{
		{`| |   "AppleClamshellState" = Yes` + "\n" + `| |   "AppleClamshellCausesSleep" = Yes`, true},
		{`"AppleClamshellState" = Yes` + "\n" + `"AppleClamshellCausesSleep" = No`, false},
		{`"AppleClamshellState" = No` + "\n" + `"AppleClamshellCausesSleep" = Yes`, false},
		{"", false},
	} {
		if got := lidSleeps(c.out); got != c.want {
			t.Errorf("lidSleeps(%q) = %v; want %v", c.out, got, c.want)
		}
	}
}

// The idle sleep setting is read from pmset, in minutes; 0 is never, as
// is a sleep something prevents.
func TestIdleSleepSetting(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		out  string
		want time.Duration
	}{
		{"System-wide power settings:\nCurrently in use:\n standby              1\n sleep                10 (sleep prevented by coreaudiod)\n displaysleep         5\n", 0},
		{"System-wide power settings:\nCurrently in use:\n standby              1\n sleep                10\n displaysleep         5\n", 10 * time.Minute},
		{"Currently in use:\n sleep                0\n", 0},
		{"Currently in use:\n displaysleep 5\n", 0},
	} {
		if got := idleSleepAfter(c.out); got != c.want {
			t.Errorf("idleSleepAfter(%q) = %s; want %s", c.out, got, c.want)
		}
	}
}

// The idle time is read from the HID system, in nanoseconds.
func TestIdleTime(t *testing.T) {
	t.Parallel()
	out := "    | |   \"HIDIdleTime\" = 125000000000\n    | |   \"HIDIdleTime\" = 3\n"
	if got := idleFor(out); got != 125*time.Second {
		t.Errorf("idleFor = %s; want 2m5s", got)
	}
	if got := idleFor("nothing"); got != 0 {
		t.Errorf("idleFor(nothing) = %s; want 0", got)
	}
}

// machine is a Mac as the sleep watch reads it.
type machine struct {
	mu      sync.Mutex
	lid     bool
	idle    time.Duration
	sleepIn time.Duration
	// prevented names what keeps the Mac awake, as pmset says it.
	prevented string
}

// A Mac that will not sleep is not said to be about to: one whose sleep
// something prevents, and one idle well past its idle sleep and still
// awake, as an unattended Mac kept awake is. Saying it would take its work
// back and stop its check-ins until someone touches it.
func TestTheSleepWatchIsQuietWhileTheMacStaysAwake(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		name string
		m    *machine
		want bool
	}{
		{"near idle sleep", &machine{sleepIn: 10 * time.Minute, idle: 9*time.Minute + 45*time.Second}, true},
		{"sleep prevented", &machine{sleepIn: 10 * time.Minute, idle: 9*time.Minute + 45*time.Second, prevented: "powerd, caffeinate"}, false},
		{"long past idle sleep", &machine{sleepIn: 10 * time.Minute, idle: 3 * time.Hour}, false},
	} {
		w := SleepWatch{Lead: 30 * time.Second, Run: c.m.run, Lid: []string{"ioreg-lid"}, Idle: []string{"ioreg-idle"}, Settings: []string{"pmset"}}
		if got := w.why(ctx) != ""; got != c.want {
			t.Errorf("%s: about to sleep = %v; want %v", c.name, got, c.want)
		}
	}
}

func (m *machine) set(f func(*machine)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(m)
}

func (m *machine) run(_ context.Context, name string, _ ...string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch name {
	case "ioreg-lid":
		state := map[bool]string{true: "Yes", false: "No"}[m.lid]
		return `"AppleClamshellState" = ` + state + "\n" + `"AppleClamshellCausesSleep" = Yes`, nil
	case "ioreg-idle":
		return `"HIDIdleTime" = ` + itoa(m.idle.Nanoseconds()), nil
	case "pmset":
		out := " sleep " + itoa(int64(m.sleepIn/time.Minute))
		if m.prevented != "" {
			out += " (sleep prevented by " + m.prevented + ")"
		}
		return out, nil
	}
	return "", errors.New("no such command")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// next waits for the watch's next word.
func next(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case w := <-ch:
		return w
	case <-time.After(5 * time.Second):
		t.Fatal("the sleep watch said nothing")
		return ""
	}
}

// The watch says once that the lid is closing, then that the machine is
// awake once it opens; it says once that idle sleep is near, and awake
// again when someone uses the machine.
func TestTheSleepWatchSaysWhenTheMachineIsAboutToSleep(t *testing.T) {
	t.Parallel()
	m := &machine{sleepIn: 10 * time.Minute}
	w := SleepWatch{Every: 5 * time.Millisecond, Lead: 30 * time.Second, Run: m.run,
		Lid: []string{"ioreg-lid"}, Idle: []string{"ioreg-idle"}, Settings: []string{"pmset"}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := w.Watch(ctx)
	m.set(func(m *machine) { m.lid = true })
	if got := next(t, ch); !strings.Contains(got, "lid") {
		t.Fatalf("first word %q; want the lid closing", got)
	}
	m.set(func(m *machine) { m.lid = false })
	if got := next(t, ch); got != "" {
		t.Fatalf("after the lid opened %q; want awake", got)
	}
	m.set(func(m *machine) { m.idle = 9*time.Minute + 45*time.Second })
	if got := next(t, ch); !strings.Contains(got, "idle") {
		t.Fatalf("near idle sleep %q; want it said", got)
	}
	m.set(func(m *machine) { m.idle = time.Second })
	if got := next(t, ch); got != "" {
		t.Fatalf("used again %q; want awake", got)
	}
	select {
	case w := <-ch:
		t.Errorf("an extra word %q", w)
	case <-time.After(50 * time.Millisecond):
	}
}

// While the machine says it is going away, it checks in no more, so its
// last check-ins before it sleeps do not bring it back online; once awake
// it checks in again.
func TestCheckInsHoldOffWhileTheMachineIsGoingToSleep(t *testing.T) {
	t.Parallel()
	c := &conductor{}
	ci := NewCheckIns(CheckInsConfig{Machine: "ann-mbp", Conductor: c, Every: 5 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	sleep := make(chan string)
	done := make(chan struct{})
	go func() { ci.Run(ctx, sleep); close(done) }()
	sleep <- "the lid is closing"
	beats, _, _ := c.seen()
	time.Sleep(50 * time.Millisecond)
	if later, _, _ := c.seen(); later > beats+1 {
		t.Errorf("checked in %d times while going to sleep; want none", later-beats)
	}
	sleep <- ""
	for b, _, _ := c.seen(); b < beats+3; b, _, _ = c.seen() {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if _, away, _ := c.seen(); len(away) != 2 || away[0] != "the lid is closing" {
		t.Errorf("going away = %q; want the lid, then stopping", away)
	}
}
