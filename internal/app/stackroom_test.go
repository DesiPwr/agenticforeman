package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/resources"
)

func dockerOf(total int64) func(context.Context) (resources.DockerMemory, error) {
	return func(context.Context) (resources.DockerMemory, error) {
		return resources.DockerMemory{TotalBytes: total}, nil
	}
}

func peakOf(n int64) func(context.Context, string) (int64, error) {
	return func(context.Context, string) (int64, error) { return n, nil }
}

func TestRecipeWarning(t *testing.T) {
	t.Parallel()
	r := pack.Recipe{Name: "pipelines", Repo: "acme/pipes", Memory: 5 << 30}
	tests := []struct {
		name  string
		room  stackRoom
		wants []string
	}{
		{name: "a recipe that fits says nothing", room: stackRoom{Docker: dockerOf(8 << 30), Peak: peakOf(0)}},
		{name: "a stated need over Docker's limit warns and says how to raise it", room: stackRoom{Docker: dockerOf(4 << 30), Peak: peakOf(0)},
			wants: []string{"[stacks.pipelines]", "5.0 GiB", "4.0 GiB", "at least 6 GiB", "Settings", "colima"}},
		{name: "a measured peak larger than the stated need counts", room: stackRoom{Docker: dockerOf(7936 << 20), Peak: peakOf(8 << 30)},
			wants: []string{"8.0 GiB", "measured", "7.8 GiB"}},
		{name: "no Docker reader says nothing", room: stackRoom{}},
		{name: "a Docker that cannot be read says so", room: stackRoom{
			Docker: func(context.Context) (resources.DockerMemory, error) {
				return resources.DockerMemory{}, errors.New("no daemon")
			}},
			wants: []string{"could not read Docker's memory", "no daemon"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.room.warnings(context.Background(), []pack.Recipe{r}, 0)
			if len(tt.wants) == 0 && len(got) > 0 {
				t.Fatalf("warnings = %q, want none", got)
			}
			all := strings.Join(got, "\n")
			for _, w := range tt.wants {
				if !strings.Contains(all, w) {
					t.Errorf("warnings = %q, want them to say %q", all, w)
				}
			}
		})
	}
}

func TestPackCheckWarnsOfARecipeLargerThanDocker(t *testing.T) {
	t.Parallel()
	dir := filePack(t, "\n[stacks.web]\nrepo = \"acme/web\"\ncompose = [\"stacks/web/compose.yaml\"]\nmemory = \"6g\"\n")
	if err := os.MkdirAll(filepath.Join(dir, "stacks", "web"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stacks", "web", "compose.yaml"), []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	room := stackRoom{Docker: dockerOf(4 << 30), Peak: peakOf(0)}
	if err := packCheckRoom(context.Background(), dir, noEnv, &composeConfig{out: `{"services":{"web":{}}}`}, room, &out); err != nil {
		t.Fatalf("packCheck: %v", err)
	}
	if !strings.Contains(out.String(), "more than Docker's whole memory") {
		t.Errorf("output = %q, want a warning that the recipe needs more than Docker has", out.String())
	}
}

// A try records the stack's peak for the next run's capacity checks, and
// warns when the stack needs more than Docker has.
func TestTryStackRecordsItsPeakAndWarns(t *testing.T) {
	t.Parallel()
	d := &tryDocker{}
	f, _ := tryBackend(t, d)
	f.b.cfg.DockerMemory = dockerOf(128 << 20)
	clone := tryClone(t)
	res, err := f.b.TryStack(context.Background(), api.TryOptions{Recipe: "web", Options: api.RunOptions{
		Repo: clone, Worktrees: filepath.Join(t.TempDir(), "wt"),
	}}, func(api.TryStep) {})
	if err != nil || !res.Passed {
		t.Fatalf("TryStack = %+v, %v; want a pass", res, err)
	}
	if peak, err := f.b.st.StackPeak(context.Background(), "acme/web"); err != nil || peak != 256<<20 {
		t.Errorf("recorded peak = %d, %v; want the try's 256 MiB", peak, err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "Raise Docker's memory") {
		t.Errorf("warnings = %q, want one saying to raise Docker's memory", res.Warnings)
	}
}
