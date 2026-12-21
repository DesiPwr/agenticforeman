package sandbox

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// statsDocker runs a check for a while, answering docker stats for the
// check's container with each of its readings in turn, the last repeated.
type statsDocker struct {
	mu        sync.Mutex
	readings  []string
	statsErr  error
	took      time.Duration
	container string
}

func (d *statsDocker) Run(ctx context.Context, _ string, args ...string) (string, error) {
	if args[0] == "stats" {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.container = args[len(args)-1]
		if d.statsErr != nil {
			return "", d.statsErr
		}
		r := d.readings[0]
		if len(d.readings) > 1 {
			d.readings = d.readings[1:]
		}
		return r + "\n", nil
	}
	if args[0] == "compose" && strings.Contains(strings.Join(args, " "), " run ") {
		select {
		case <-time.After(d.took):
		case <-ctx.Done():
		}
	}
	return "", nil
}

// An in-stack check's run measures its container's CPU, in cores on
// average and at peak, and its memory peak, from docker stats as it runs.
func TestRunCheckMeasuresTheChecksCoresAndMemory(t *testing.T) {
	t.Parallel()
	d := &statsDocker{readings: []string{"200.00%\t1GiB / 8GiB", "400.00%\t2GiB / 8GiB"}, took: 200 * time.Millisecond}
	st := StackStatus{Project: "afm1-dev-1", Dir: t.TempDir(), ComposeFile: "c.yml"}
	rc := runCheck(context.Background(), d, st, "make test", "make test", time.Minute, time.Now, 5*time.Millisecond)
	if !rc.Passed {
		t.Fatalf("check failed: %s", rc.Output)
	}
	if rc.CoresPeak != 4 || rc.MemoryPeak != 2<<30 {
		t.Errorf("peak = %.2f cores, %d bytes; want 4 cores and 2 GiB", rc.CoresPeak, rc.MemoryPeak)
	}
	if rc.Cores <= 2 || rc.Cores > 4 {
		t.Errorf("average = %.2f cores; want between the readings, mostly 4", rc.Cores)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !strings.HasPrefix(d.container, "afm1-dev-1-"+checkService+"-") {
		t.Errorf("stats read %q; want the check's own container", d.container)
	}
}

// A check that ends before its first reading is recorded as the least it
// could have used, so it is measured; one whose readings all failed is not.
func TestRunCheckMeasuresAShortCheckAndNotAFailedReading(t *testing.T) {
	t.Parallel()
	st := StackStatus{Project: "afm1-dev-1", Dir: t.TempDir(), ComposeFile: "c.yml"}
	short := runCheck(context.Background(), &statsDocker{readings: []string{"100%\t1GiB / 8GiB"}}, st, "lint", "lint", time.Minute, time.Now, time.Hour)
	if short.Cores != MinCheckCores || short.CoresPeak != MinCheckCores {
		t.Errorf("short check = %.2f cores average, %.2f peak; want the least, %.2f", short.Cores, short.CoresPeak, MinCheckCores)
	}
	failed := runCheck(context.Background(), &statsDocker{statsErr: errors.New("no such container"), took: 50 * time.Millisecond},
		st, "lint", "lint", time.Minute, time.Now, 2*time.Millisecond)
	if failed.Cores != 0 || failed.CoresPeak != 0 || failed.MemoryPeak != 0 {
		t.Errorf("failed readings = %+v; want no measurement", failed)
	}
}

func TestParseCheckStats(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]checkSample{
		"312.50%\t1.5GiB / 7.75GiB": {cores: 3.125, memory: 3 << 29},
		"0.00%\t512MiB / 8GiB":      {cores: 0, memory: 512 << 20},
	} {
		got, err := parseCheckStats(in)
		if err != nil || got != want {
			t.Errorf("parseCheckStats(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "lots\t1GiB / 2GiB", "10%\tlots"} {
		if _, err := parseCheckStats(bad); err == nil {
			t.Errorf("parseCheckStats(%q) read it", bad)
		}
	}
}
