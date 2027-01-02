package resources

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/disk"
)

// The Resources page shows Docker's limit and use beside the machine's.
func TestSampleReadsDocker(t *testing.T) {
	s := newTestSampler(t, Config{
		Procs:  fakeProcs{},
		Events: &fakeEvents{},
		Docker: func(context.Context) (DockerMemory, error) {
			return DockerMemory{TotalBytes: 8 << 30, UsedBytes: 3 << 30}, nil
		},
	})
	got, err := s.Sample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d := got.Machine.Docker; d == nil || d.TotalBytes != 8<<30 || d.UsedBytes != 3<<30 {
		t.Errorf("Docker = %+v, want 8 GiB with 3 used", d)
	}
}

func TestSampleKeepsTheRestWhenDockerFails(t *testing.T) {
	ev := &fakeEvents{}
	s := newTestSampler(t, Config{
		Procs:  fakeProcs{},
		Events: ev,
		Docker: func(context.Context) (DockerMemory, error) {
			return DockerMemory{}, errors.New("docker is not running")
		},
	})
	got, err := s.Sample(context.Background())
	if err == nil {
		t.Error("a failed Docker read was not reported")
	}
	if got.Machine.Docker != nil || len(ev.kinds) != 1 {
		t.Errorf("Docker %+v, events %v: want no Docker reading and the sample recorded", got.Machine.Docker, ev.kinds)
	}
}

// Each sample carries free disk space, which afm top and the inbox show.
func TestSampleReadsTheDisks(t *testing.T) {
	space := disk.Space{HostFree: 90 * disk.GB, DockerFree: 30 * disk.GB, Docker: true}
	s := newTestSampler(t, Config{Procs: fakeProcs{}, Events: &fakeEvents{},
		Disk: func(context.Context) (disk.Space, error) { return space, nil }})
	got, err := s.Sample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Machine.Disk == nil || *got.Machine.Disk != space {
		t.Errorf("Disk = %+v, want %+v", got.Machine.Disk, space)
	}
	s = newTestSampler(t, Config{Procs: fakeProcs{}, Events: &fakeEvents{},
		Disk: func(context.Context) (disk.Space, error) { return disk.Space{}, errors.New("statfs: boom") }})
	if got, err := s.Sample(context.Background()); err == nil || got.Machine.Disk != nil {
		t.Errorf("a failed disk read gave %+v, %v; want no reading and the error", got.Machine.Disk, err)
	}
}

// A run records each ticket's stack, each time it grows, so the capacity
// checks know the recipe's real need, and a stack smaller than another still
// shows what it took.
func TestSampleReportsEachNewStackPeak(t *testing.T) {
	use := map[string]Usage{"p1": {MemoryBytes: 2 << 30}, "p2": {MemoryBytes: 3 << 30}}
	var peaks []string
	s := newTestSampler(t, Config{
		Procs:  fakeProcs{},
		Events: &fakeEvents{},
		Stacks: fakeStacks{use: use},
		Projects: func(context.Context) (map[string]string, error) {
			return map[string]string{"A-1": "p1", "A-2": "p2"}, nil
		},
		StackPeak: func(_ context.Context, stack string, n int64) {
			peaks = append(peaks, fmt.Sprintf("%s %d", stack, n>>30))
		},
	})
	for _, p2 := range []int64{3 << 30, 2 << 30, 4 << 30} {
		use["p2"] = Usage{MemoryBytes: p2}
		if _, err := s.Sample(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(peaks)
	if want := []string{"p1 2", "p2 3", "p2 4"}; !slices.Equal(peaks, want) {
		t.Errorf("peaks reported %q, want %q in GiB", peaks, want)
	}
}
