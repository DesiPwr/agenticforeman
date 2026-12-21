package resources

import (
	"context"
	"errors"
	"testing"
)

// Docker's limit is what docker info says the VM has; its use is every
// running container's, not only afm's.
func TestDockerMemory(t *testing.T) {
	f := &fakeRun{outs: map[string]string{
		"docker info":  "8321499136\n",
		"docker stats": "1GiB / 7.75GiB\n512MiB / 7.75GiB\n\n",
	}}
	got, err := Docker{run: f.run}.Memory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := (DockerMemory{TotalBytes: 8321499136, UsedBytes: 1<<30 + 512<<20}); got != want {
		t.Errorf("Memory = %+v, want %+v", got, want)
	}
}

func TestDockerMemoryWithNoContainers(t *testing.T) {
	f := &fakeRun{outs: map[string]string{"docker info": "8321499136\n", "docker stats": ""}}
	got, err := Docker{run: f.run}.Memory(context.Background())
	if err != nil || got != (DockerMemory{TotalBytes: 8321499136}) {
		t.Errorf("Memory = %+v, %v; want the total and nothing used", got, err)
	}
}

func TestDockerMemoryReportsFailures(t *testing.T) {
	boom := errors.New("boom")
	if _, err := (Docker{run: (&fakeRun{err: boom}).run}).Memory(context.Background()); !errors.Is(err, boom) {
		t.Errorf("docker info failing: %v, want boom", err)
	}
	for name, outs := range map[string]map[string]string{
		"a total that is no number": {"docker info": "lots\n", "docker stats": ""},
		"a zero total":              {"docker info": "0\n", "docker stats": ""},
		"stats failing":             {"docker info": "1024\n"},
		"a use that is no size":     {"docker info": "1024\n", "docker stats": "lots / 1GiB\n"},
	} {
		if _, err := (Docker{run: (&fakeRun{outs: outs, err: boom}).run}).Memory(context.Background()); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
