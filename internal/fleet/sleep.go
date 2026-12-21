package fleet

import (
	"bufio"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// SleepWatch tells a worker, while it can, that its Mac is about to sleep:
// the lid shut on a Mac that sleeps when it is shut, or the machine idle
// to within Lead of its idle sleep setting. It reads macOS's own figures
// with ioreg and pmset, every Every. It says each once, then "" once the
// machine is in use again, so the worker can tell its conductor to take
// its work back at once, and check in again when it is awake.
type SleepWatch struct {
	Every time.Duration
	Lead  time.Duration
	// Run runs a command and returns its output; nil runs it.
	Run func(ctx context.Context, name string, args ...string) (string, error)
	// The commands read: the lid, the idle time and the power settings.
	// Empty fields read macOS's own.
	Lid, Idle, Settings []string
}

// The macOS commands the watch reads.
var (
	lidCommand      = []string{"ioreg", "-r", "-k", "AppleClamshellState", "-d", "1"}
	idleCommand     = []string{"ioreg", "-c", "IOHIDSystem", "-d", "4"}
	settingsCommand = []string{"pmset", "-g"}
)

// Watch reads the machine until ctx ends, saying on the channel why it is
// about to sleep, and "" once it is awake again.
func (w SleepWatch) Watch(ctx context.Context) <-chan string {
	if w.Every <= 0 {
		w.Every = 2 * time.Second
	}
	if w.Lead <= 0 {
		w.Lead = 30 * time.Second
	}
	if w.Run == nil {
		w.Run = runCommand
	}
	ch := make(chan string)
	go func() {
		t := time.NewTicker(w.Every)
		defer t.Stop()
		said := ""
		for {
			why := w.why(ctx)
			if why != said {
				select {
				case ch <- why:
					said = why
				case <-ctx.Done():
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return ch
}

// why is why the machine is about to sleep, "" when it is not.
func (w SleepWatch) why(ctx context.Context) string {
	if out, err := w.read(ctx, w.Lid, lidCommand); err == nil && lidSleeps(out) {
		return "the lid is closed, so this Mac is going to sleep"
	}
	settings, err := w.read(ctx, w.Settings, settingsCommand)
	after := idleSleepAfter(settings)
	if err != nil || after <= 0 {
		return ""
	}
	out, err := w.read(ctx, w.Idle, idleCommand)
	if err != nil {
		return ""
	}
	// Only in the lead-up to idle sleep: idle well past it and still awake,
	// something keeps the Mac awake and it is not going to sleep.
	if idle := idleFor(out); idle < after-w.Lead || idle > after+w.Lead {
		return ""
	}
	return "this Mac has been idle for nearly " + after.String() + " and sleeps then"
}

func (w SleepWatch) read(ctx context.Context, cmd, fallback []string) (string, error) {
	if len(cmd) == 0 {
		cmd = fallback
	}
	return w.Run(ctx, cmd[0], cmd[1:]...)
}

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).Output() //nolint:gosec // G204: macOS's own ioreg and pmset, fixed arguments
	return string(out), err                                      //nolint:wrapcheck // read as a no
}

// lidSleeps is whether ioreg says the lid is shut and that sleeps the Mac.
func lidSleeps(out string) bool {
	return strings.Contains(out, `"AppleClamshellState" = Yes`) && strings.Contains(out, `"AppleClamshellCausesSleep" = Yes`)
}

// idleSleepAfter is pmset's idle sleep setting; zero is never, as it is
// while pmset says something prevents sleep.
func idleSleepAfter(out string) time.Duration {
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 2 && f[0] == "sleep" {
			if strings.Contains(sc.Text(), "sleep prevented by") {
				return 0
			}
			n, err := strconv.Atoi(f[1])
			if err != nil {
				return 0
			}
			return time.Duration(n) * time.Minute
		}
	}
	return 0
}

// idleFor is how long ioreg says nobody has used the machine: its first
// HIDIdleTime, in nanoseconds.
func idleFor(out string) time.Duration {
	_, rest, ok := strings.Cut(out, `"HIDIdleTime" = `)
	if !ok {
		return 0
	}
	digits := rest
	if i := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
		digits = rest[:i]
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0
	}
	return time.Duration(n)
}
