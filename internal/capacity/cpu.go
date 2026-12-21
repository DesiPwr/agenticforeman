package capacity

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// cpuTicks are the CPU's time counters since boot, summed over every core:
// the ticks spent idle and the ticks in all.
type cpuTicks struct {
	idle, total uint64
}

// defaultSettle is how long a meter's first reading waits between its two
// samples, so it measures now rather than the average since boot.
const defaultSettle = 500 * time.Millisecond

// CPUMeter measures the share of CPU time spent idle since its last
// reading, so a gate polled each minute sees the last minute, as the load
// average is smoothed. The CPU afm's own process used counts as idle: afm's
// server answering its UI is not load that should hold back the builds it
// runs. It is safe for concurrent use.
type CPUMeter struct {
	read   func(context.Context) (cpuTicks, error) // nil reads this machine
	settle time.Duration                           // zero is defaultSettle
	// own is the CPU time afm's process has used; nil reads this process
	// when read is nil too, and counts none beside a read of its own.
	own   func() (time.Duration, error)
	now   func() time.Time // nil is time.Now
	cores int              // zero is runtime.NumCPU

	mu       sync.Mutex
	last     cpuSample
	seen     bool
	idle     float64
	ownShare float64
	measured bool
}

// cpuSample is one reading of the machine's counters and of afm's own CPU
// time, and when it was taken.
type cpuSample struct {
	ticks cpuTicks
	own   time.Duration
	at    time.Time
}

// Idle returns the percent of CPU time idle since the last reading, afm's
// own counted as idle. A machine whose CPU afm cannot read returns
// errors.ErrUnsupported.
func (m *CPUMeter) Idle(ctx context.Context) (float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now, err := m.sample(ctx)
	if err != nil {
		return 0, err
	}
	if !m.seen {
		m.last, m.seen = now, true
		if err := wait(ctx, cmp.Or(m.settle, defaultSettle)); err != nil {
			return 0, err
		}
		if now, err = m.sample(ctx); err != nil {
			return 0, err
		}
	}
	m.measure(now)
	return m.idle, nil
}

// Own returns the percent of the machine's CPU afm's own process used over
// the last reading, which Idle counted as idle.
func (m *CPUMeter) Own() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ownShare
}

// measure takes the idle share between the last sample and now. Counters
// that went back (a 32-bit counter wrapping) start a new baseline; no time
// passed keeps the last share. With neither measured yet, the share since
// boot stands in, with none of it afm's own.
func (m *CPUMeter) measure(now cpuSample) {
	prev := m.last
	m.last = now
	p, n := prev.ticks, now.ticks
	switch {
	case n.total < p.total || n.idle < p.idle, n.total == p.total:
		if !m.measured && n.total > 0 {
			m.idle, m.measured = percent(n.idle, n.total), true
		}
	default:
		m.ownShare = m.ownPercent(now.own-prev.own, now.at.Sub(prev.at))
		m.idle = min(percent(n.idle-p.idle, n.total-p.total)+m.ownShare, 100)
		m.measured = true
	}
}

// ownPercent is afm's CPU time used over wall as a percent of every core.
func (m *CPUMeter) ownPercent(used, wall time.Duration) float64 {
	cores := cmp.Or(m.cores, runtime.NumCPU())
	if used <= 0 || wall <= 0 {
		return 0
	}
	return min(used.Seconds()*100/(wall.Seconds()*float64(cores)), 100)
}

func percent(part, whole uint64) float64 {
	return float64(part) * 100 / float64(whole)
}

// sample reads the machine's counters, then afm's own CPU time and the
// clock. afm's own time that cannot be read counts as none used.
func (m *CPUMeter) sample(ctx context.Context) (cpuSample, error) {
	read, own := m.read, m.own
	if read == nil {
		read = readCPUTicks
		if own == nil {
			own = ownCPU
		}
	}
	ticks, err := read(ctx)
	if err != nil {
		return cpuSample{}, err
	}
	s := cpuSample{ticks: ticks, at: time.Now()}
	if own != nil {
		if used, err := own(); err == nil {
			s.own = used
		}
	}
	if m.now != nil {
		s.at = m.now()
	}
	return s, nil
}

func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("read CPU idle: %w", ctx.Err())
	}
}

// parseProcStat reads the first line of /proc/stat: user, nice, system,
// idle, iowait, irq, softirq and steal ticks. Time waiting on disk counts as
// idle, as the CPU is free for other work then. Guest time is already in
// user, so it is not added again.
func parseProcStat(s string) (cpuTicks, error) {
	line, _, _ := strings.Cut(s, "\n")
	f := strings.Fields(line)
	if len(f) < 9 || f[0] != "cpu" {
		return cpuTicks{}, errors.New("read /proc/stat: no cpu line with eight counters")
	}
	var t cpuTicks
	for i, v := range f[1:9] {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return cpuTicks{}, fmt.Errorf("read /proc/stat: %w", err)
		}
		t.total += n
		if i == 3 || i == 4 {
			t.idle += n
		}
	}
	return t, nil
}
