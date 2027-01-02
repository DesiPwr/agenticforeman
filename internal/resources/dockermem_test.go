package resources

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// Docker's limit is what docker info says the VM has; its use is every
// running container's, not only afm's, and each is named.
func TestDockerMemory(t *testing.T) {
	f := &fakeRun{outs: map[string]string{
		"docker info":  "8321499136\n",
		"docker stats": "afm7-dev-1-afm-check-12\t1GiB / 7.75GiB\nacme-db-1\t512MiB / 7.75GiB\n\n",
	}}
	got, err := Docker{run: f.run}.Memory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := (DockerMemory{TotalBytes: 8321499136, UsedBytes: 1<<30 + 512<<20, Containers: []ContainerMemory{
		{Name: "afm7-dev-1-afm-check-12", Bytes: 1 << 30}, {Name: "acme-db-1", Bytes: 512 << 20},
	}}); !reflect.DeepEqual(got, want) {
		t.Errorf("Memory = %+v, want %+v", got, want)
	}
}

func TestDockerMemoryWithNoContainers(t *testing.T) {
	f := &fakeRun{outs: map[string]string{"docker info": "8321499136\n", "docker stats": ""}}
	got, err := Docker{run: f.run}.Memory(context.Background())
	if err != nil || !reflect.DeepEqual(got, DockerMemory{TotalBytes: 8321499136}) {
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
		"a use that is no size":     {"docker info": "1024\n", "docker stats": "acme-db-1\tlots / 1GiB\n"},
	} {
		if _, err := (Docker{run: (&fakeRun{outs: outs, err: boom}).run}).Memory(context.Background()); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
