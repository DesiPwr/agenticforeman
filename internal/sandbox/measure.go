package sandbox

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/resources"
)

// measureEvery is how often a running in-stack check's container is read
// . docker stats takes about two seconds itself.
const measureEvery = 5 * time.Second

// MinCheckCores is what a check that ended before its first reading is
// recorded as using: too short to matter, but measured, so the check queue
// does not hold it alone as a check never seen.
const MinCheckCores = 0.1

// checkSample is one reading of a check's container: the cores it kept
// busy and its memory in bytes.
type checkSample struct {
	cores  float64
	memory int64
}

// meter reads a check's container while it runs.
type meter struct {
	mu      sync.Mutex
	samples []checkSample
	tries   int
}

// measure reads container every interval until the func it returns is
// called, which gives the check's cores on average and at peak and its
// memory peak, all zero when every reading failed.
func measure(ctx context.Context, d Docker, container string, every time.Duration) func() (float64, float64, int64) {
	ctx, cancel := context.WithCancel(ctx)
	m := &meter{}
	var wg sync.WaitGroup
	wg.Go(func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			m.read(ctx, d, container)
		}
	})
	return func() (float64, float64, int64) {
		cancel()
		wg.Wait()
		return m.result()
	}
}

func (m *meter) read(ctx context.Context, d Docker, container string) {
	out, err := d.Run(ctx, "", "stats", "--no-stream", "--format", "{{.CPUPerc}}\t{{.MemUsage}}", container)
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	m.tries++
	if err != nil {
		return
	}
	if s, err := parseCheckStats(out); err == nil {
		m.samples = append(m.samples, s)
	}
}

func (m *meter) result() (float64, float64, int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.samples) == 0 {
		if m.tries == 0 {
			return MinCheckCores, MinCheckCores, 0
		}
		return 0, 0, 0
	}
	var sum, peak float64
	var mem int64
	for _, s := range m.samples {
		sum += s.cores
		peak = max(peak, s.cores)
		mem = max(mem, s.memory)
	}
	return max(sum/float64(len(m.samples)), MinCheckCores), max(peak, MinCheckCores), mem
}

// parseCheckStats reads docker stats' "312.50%\t1.5GiB / 7.75GiB": the
// CPU in percent of one core, and the memory used.
func parseCheckStats(s string) (checkSample, error) {
	cpu, mem, ok := strings.Cut(strings.TrimSpace(s), "\t")
	if !ok {
		return checkSample{}, fmt.Errorf("docker stats %q has no CPU and memory", s)
	}
	pct, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(cpu), "%"), 64)
	if err != nil {
		return checkSample{}, fmt.Errorf("docker stats CPU %q is not a percent: %w", cpu, err)
	}
	used, err := resources.ParseMemUsage(mem)
	if err != nil {
		return checkSample{}, fmt.Errorf("docker stats: %w", err)
	}
	return checkSample{cores: pct / 100, memory: used}, nil
}
