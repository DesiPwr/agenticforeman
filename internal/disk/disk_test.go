package disk

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLowSaysWhichDiskIsUnderItsThreshold(t *testing.T) {
	l := Limits{}.WithDefaults()
	tests := []struct {
		name string
		s    Space
		want string
	}{
		{name: "both roomy", s: Space{HostFree: 100 * GB, DockerFree: 50 * GB, Docker: true}},
		{name: "host low", s: Space{HostFree: 12 * GB, DockerFree: 50 * GB, Docker: true}, want: "low disk: 12 GB free on the host, under 20 GB"},
		{name: "docker low", s: Space{HostFree: 100 * GB, DockerFree: 3 * GB / 2, Docker: true}, want: "low disk: 1.5 GB free in Docker, under 20 GB"},
		{name: "docker unread", s: Space{HostFree: 100 * GB}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := l.Low(tt.s); got != tt.want {
				t.Errorf("Low = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestUnderFloor(t *testing.T) {
	l := Limits{}.WithDefaults()
	tests := []struct {
		s    Space
		want bool
	}{
		{Space{HostFree: 6 * GB, DockerFree: 6 * GB, Docker: true}, false},
		{Space{HostFree: 4 * GB, DockerFree: 60 * GB, Docker: true}, true},
		{Space{HostFree: 60 * GB, DockerFree: 4 * GB, Docker: true}, true},
		{Space{HostFree: 60 * GB, DockerFree: 0}, false},
	}
	for _, tt := range tests {
		if got := l.UnderFloor(tt.s); got != tt.want {
			t.Errorf("UnderFloor(%+v) = %v, want %v", tt.s, got, tt.want)
		}
	}
}

func TestParseDF(t *testing.T) {
	out := "Filesystem           1024-blocks    Used Available Capacity Mounted on\noverlay               61202244  25086076  33974056  42% /\n"
	got, err := parseDF(out)
	if err != nil || got != 33974056*1024 {
		t.Fatalf("parseDF = %d, %v", got, err)
	}
	if _, err := parseDF("nonsense"); err == nil {
		t.Error("parseDF of nonsense succeeded")
	}
}

func TestReaderReadsHostAndDocker(t *testing.T) {
	r := Reader{Path: t.TempDir(), Docker: true, run: func(context.Context, string, ...string) (string, error) {
		return "Filesystem 1024-blocks Used Available Capacity Mounted on\noverlay 100 50 40 50% /\n", nil
	}}
	s, err := r.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.HostFree <= 0 || !s.Docker || s.DockerFree != 40*1024 {
		t.Errorf("space = %+v", s)
	}
	r.run = func(context.Context, string, ...string) (string, error) { return "", errors.New("no docker") }
	s, err = r.Read(context.Background())
	if err != nil || s.Docker {
		t.Errorf("a failed Docker read gave %+v, %v; want the host alone", s, err)
	}
}

// script reads the given spaces in turn, repeating the last.
type script struct {
	mu     sync.Mutex
	spaces []Space
	reads  int
}

func (s *script) read(context.Context) (Space, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := min(s.reads, len(s.spaces)-1)
	s.reads++
	return s.spaces[i], nil
}

func TestWaitHoldsUntilThereIsRoomAndNotesWhy(t *testing.T) {
	low := Space{HostFree: 2 * GB}
	sc := &script{spaces: []Space{low, low, {HostFree: 80 * GB}}}
	var notes []string
	g := &Guard{Read: sc.read, Every: time.Millisecond, Note: func(_ context.Context, key, reason string) {
		notes = append(notes, key+": "+reason)
	}}
	if err := g.Wait(context.Background(), "DEV-1"); err != nil {
		t.Fatal(err)
	}
	want := []string{"DEV-1: low disk: 2.0 GB free on the host, under 20 GB", "DEV-1: "}
	if strings.Join(notes, "|") != strings.Join(want, "|") {
		t.Errorf("notes = %q, want %q", notes, want)
	}
}

func TestWaitEndsWithItsContext(t *testing.T) {
	g := &Guard{Read: (&script{spaces: []Space{{HostFree: GB}}}).read, Every: time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := g.Wait(ctx, "DEV-1"); err == nil {
		t.Error("Wait returned no error with the disk still low")
	}
}

func TestWatchStopsOnceUnderTheFloor(t *testing.T) {
	sc := &script{spaces: []Space{{HostFree: 30 * GB}, {HostFree: 9 * GB}, {HostFree: 4 * GB}}}
	g := &Guard{Read: sc.read, Every: time.Millisecond}
	hit := make(chan Space, 4)
	end := g.Watch(context.Background(), func(s Space) { hit <- s })
	defer end()
	select {
	case s := <-hit:
		if s.HostFree != 4*GB {
			t.Errorf("stopped at %+v, want the reading under the floor", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Watch never stopped the check")
	}
	end()
	if len(hit) != 0 {
		t.Error("Watch stopped the check more than once")
	}
}

func TestANilGuardChecksNothing(t *testing.T) {
	var g *Guard
	if err := g.Wait(context.Background(), "DEV-1"); err != nil {
		t.Fatal(err)
	}
	g.Watch(context.Background(), func(Space) { t.Error("a nil guard stopped a check") })()
	if g.Low(context.Background()) != "" {
		t.Error("a nil guard found the disk low")
	}
}

func TestGBFormat(t *testing.T) {
	for b, want := range map[int64]string{0: "0.0 GB", 329 << 20: "0.3 GB", 12 * GB: "12 GB", 228 * GB: "228 GB"} {
		if got := FormatGB(b); got != want {
			t.Errorf("FormatGB(%d) = %q, want %q", b, got, want)
		}
	}
}
