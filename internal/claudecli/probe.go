package claudecli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/safeenv"
)

// ErrUsageUnreadable means `claude -p "/usage"` printed text afm could not
// read the weekly figure from. Its output is written for people, so a new
// CLI may change it; the figure is then unknown, not 0% or 100%.
var ErrUsageUnreadable = errors.New("plan usage text not understood")

// probeTimeout bounds one probe. /usage takes no model turn, so it answers
// in a second or two; a hung CLI must not hold up the capacity checks.
const probeTimeout = 30 * time.Second

// weeklyLine is the one line the probe reads, as Claude Code 2.1.284 prints
// it: "Current week (all models): 69% used · resets Nov 29 at 8am (...)".
var weeklyLine = regexp.MustCompile(`(?m)^\s*Current week \(all models\):\s*(\d+(?:\.\d+)?)%\s+used`)

// ParseWeekly reads the plan's weekly usage, 0 to 1, from the text of
// `claude -p "/usage"`.
func ParseWeekly(text string) (float64, error) {
	m := weeklyLine.FindStringSubmatch(text)
	if m == nil {
		return 0, fmt.Errorf("no %q line: %w", "Current week (all models)", ErrUsageUnreadable)
	}
	pct, err := strconv.ParseFloat(m[1], 64)
	if err != nil || pct > 100 {
		return 0, fmt.Errorf("weekly usage %s%% is not a percentage: %w", m[1], ErrUsageUnreadable)
	}
	return pct / 100, nil
}

// resetPart is the reset on the weekly line: "resets Nov 29 at 8am
// (America/New_York)". The minutes and the time zone may be left out.
var resetPart = regexp.MustCompile(`(?m)^\s*Current week \(all models\):.*?resets\s+([A-Z][a-z]{2})\s+(\d{1,2})\s+at\s+` +
	`(\d{1,2})(?::(\d{2}))?\s*(am|pm)(?:\s*\(([^)]+)\))?`)

// halfYear is how far from now a reset may be before it is taken to be in
// the year before or after: the text gives no year.
const halfYear = 182 * 24 * time.Hour

// ParseReset reads when the plan's week resets from the text of `claude -p
// "/usage"`, or the zero time when it cannot. The text has no year, so the
// reset is taken as the one nearest now; with no time zone it is now's.
func ParseReset(text string, now time.Time) time.Time {
	m := resetPart.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}
	}
	month, err := time.Parse("Jan", m[1])
	if err != nil {
		return time.Time{}
	}
	loc := now.Location()
	if m[6] != "" {
		if loc, err = time.LoadLocation(m[6]); err != nil {
			return time.Time{}
		}
	}
	day, _ := strconv.Atoi(m[2])
	hour, _ := strconv.Atoi(m[3])
	minute, _ := strconv.Atoi(m[4]) // empty when left out, which is 0
	if hour < 1 || hour > 12 || minute > 59 {
		return time.Time{}
	}
	hour %= 12
	if m[5] == "pm" {
		hour += 12
	}
	at := time.Date(now.Year(), month.Month(), day, hour, minute, 0, 0, loc)
	switch {
	case at.Sub(now) > halfYear:
		at = at.AddDate(-1, 0, 0)
	case now.Sub(at) > halfYear:
		at = at.AddDate(1, 0, 0)
	}
	return at
}

// Probe is the last reading of the plan's weekly usage from `claude -p
// "/usage"`. Known is false until a probe is read, and after one that
// could not be; Reason then says why. ResetsAt is when the week the figure
// is for resets, zero when the text did not say in a form afm reads.
type Probe struct {
	Known    bool      `json:"known"`
	Weekly   float64   `json:"weekly"`
	At       time.Time `json:"at"`
	ResetsAt time.Time `json:"resets_at,omitzero"`
	Reason   string    `json:"reason,omitempty"`
}

// ProbeUsage runs `claude -p "/usage"`, which reports the plan's weekly
// usage without a model turn, so usage is known before a run's first turn.
// PlanUsage counts the figure from then on, until the next probe replaces
// it. A probe that fails is unknown, and PlanUsage falls back to what turns
// reported.
func (r *Runner) ProbeUsage(ctx context.Context) (Probe, error) {
	now := time.Now()
	weekly, text, err := r.readUsage(ctx)
	p := Probe{Known: err == nil, Weekly: weekly, At: now, ResetsAt: ParseReset(text, now)}
	if err != nil {
		p.Reason = err.Error()
	}
	r.mu.Lock()
	r.probe = p
	r.mu.Unlock()
	return p, err
}

// UsageProbe is the last probe, for showing where it stands.
func (r *Runner) UsageProbe() Probe {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.probe
}

// readUsage is the weekly figure, and the text it was read from, which
// also says when the week resets.
func (r *Runner) readUsage(ctx context.Context) (float64, string, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	//nolint:gosec // G204: running the configured CLI with afm's own flags is the point.
	cmd := exec.CommandContext(ctx, r.cfg.Bin, "-p", "/usage")
	cmd.Env = safeenv.Without(r.cfg.Env)
	var stdout bytes.Buffer
	stderr := &tail{max: 4096}
	cmd.Stdout, cmd.Stderr = &stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		return 0, "", fmt.Errorf("claude -p /usage: %w: %s", err, stderr.String())
	}
	weekly, err := ParseWeekly(stdout.String())
	if err != nil {
		return 0, "", fmt.Errorf("claude -p /usage printed %q: %w", firstLines(stdout.String(), 300), err)
	}
	return weekly, stdout.String(), nil
}

// firstLines is the start of s, at most n bytes, for saying what a probe
// could not read without logging a whole session breakdown.
func firstLines(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
