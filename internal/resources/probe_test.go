package resources

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestParsePS(t *testing.T) {
	out := "  100  2048  12.5\n 100 1024 0.0\n\n200 10 3,5\n"
	got, err := parsePS(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []Process{
		{PGID: 100, Usage: Usage{CPUPercent: 12.5, MemoryBytes: 2048 << 10}},
		{PGID: 100, Usage: Usage{MemoryBytes: 1024 << 10}},
		{PGID: 200, Usage: Usage{CPUPercent: 3.5, MemoryBytes: 10 << 10}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	for _, bad := range []string{"100 2048", "x 1 1", "1 x 1", "1 1 x"} {
		if _, err := parsePS(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestParseMemUsage(t *testing.T) {
	for in, want := range map[string]int64{
		"12.5MiB / 7.6GiB": 12.5 * (1 << 20),
		"1GiB / 2GiB":      1 << 30,
		"512KiB / 1GiB":    512 << 10,
		"10B / 1GiB":       10,
		"1.5kB / 1GB":      1500,
		"2MB / 1GB":        2e6,
		"1GB / 2GB":        1e9,
	} {
		got, err := parseMemUsage(in)
		if err != nil || got != want {
			t.Errorf("%q: got %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "lots / 1GiB", "12XB / 1GiB"} {
		if _, err := parseMemUsage(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

type fakeRun struct {
	outs  map[string]string
	err   error
	calls []string
}

func (f *fakeRun) run(_ context.Context, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	for prefix, out := range f.outs {
		if strings.HasPrefix(line, prefix) {
			return out, nil
		}
	}
	return "", f.err
}

func TestDockerStacksSumsEachProjectsContainers(t *testing.T) {
	f := &fakeRun{outs: map[string]string{
		"docker ps":    "aaa\tafm7-dev-1\nbbb\tafm7-dev-1\nccc\tother\nddd\tafm7-dev-2\n",
		"docker stats": "aaa\t10.00%\t100MiB / 8GiB\nbbb\t5.50%\t50MiB / 8GiB\nddd\t1%\t1GiB / 8GiB\n",
	}}
	d := Docker{run: f.run}
	got, err := d.Stacks(context.Background(), []string{"afm7-dev-1", "afm7-dev-2", "afm7-dev-3"})
	if err != nil {
		t.Fatal(err)
	}
	if u := got["afm7-dev-1"]; u.CPUPercent != 15.5 || u.MemoryBytes != 150<<20 {
		t.Errorf("dev-1: %+v", u)
	}
	if u := got["afm7-dev-2"]; u.CPUPercent != 1 || u.MemoryBytes != 1<<30 {
		t.Errorf("dev-2: %+v", u)
	}
	if _, ok := got["other"]; ok {
		t.Error("a project not asked about was read")
	}
	if last := f.calls[len(f.calls)-1]; strings.Contains(last, "ccc") {
		t.Errorf("stats asked about another project's container: %s", last)
	}
}

func TestDockerStacksAsksNothingWithNoContainers(t *testing.T) {
	f := &fakeRun{outs: map[string]string{"docker ps": "ccc\tother\n"}}
	got, err := Docker{run: f.run}.Stacks(context.Background(), []string{"afm7-dev-1"})
	if err != nil || len(got) != 0 || len(f.calls) != 1 {
		t.Errorf("got %v, %v after %v; want nothing and no stats call", got, err, f.calls)
	}
	if got, err := (Docker{run: f.run}).Stacks(context.Background(), nil); err != nil || len(got) != 0 {
		t.Errorf("no projects: %v, %v", got, err)
	}
}

func TestDockerStacksReportsFailures(t *testing.T) {
	boom := errors.New("boom")
	if _, err := (Docker{run: (&fakeRun{err: boom}).run}).Stacks(context.Background(), []string{"p"}); !errors.Is(err, boom) {
		t.Errorf("ps failure: %v", err)
	}
	f := &fakeRun{err: boom, outs: map[string]string{"docker ps": "aaa\tp\n"}}
	if _, err := (Docker{run: f.run}).Stacks(context.Background(), []string{"p"}); !errors.Is(err, boom) {
		t.Errorf("stats failure: %v", err)
	}
	f = &fakeRun{outs: map[string]string{"docker ps": "aaa\tp\n", "docker stats": "aaa\tlots\t1MiB / 1GiB\n"}}
	if _, err := (Docker{run: f.run}).Stacks(context.Background(), []string{"p"}); err == nil {
		t.Error("bad stats line: no error")
	}
}

func TestPSReadsThisMachine(t *testing.T) {
	rows, err := PS{}.Processes(context.Background())
	if err != nil {
		t.Skipf("not run: ps unavailable: %v", err)
	}
	if len(rows) == 0 {
		t.Error("ps listed no processes, not even this test")
	}
}

func TestMemInfoTotal(t *testing.T) {
	path := t.TempDir() + "/meminfo"
	if err := os.WriteFile(path, []byte("MemFree: 1 kB\nMemTotal:       16384 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := memInfoTotal(path); got != 16384<<10 {
		t.Errorf("got %d, want %d", got, 16384<<10)
	}
	if got := memInfoTotal(path + "-missing"); got != 0 {
		t.Errorf("missing file: %d", got)
	}
}

func TestMemoryTotalOfThisMachine(t *testing.T) {
	if MemoryTotal(context.Background()) <= 0 {
		t.Skip("not run: this OS does not say its memory size")
	}
}
