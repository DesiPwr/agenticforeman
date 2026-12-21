package stackimage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeDocker is the docker CLI as far as these images go: each image's
// labels, the containers running from each, and every command it was given.
type fakeDocker struct {
	mu      sync.Mutex
	labels  map[string]map[string]string // by image; nil labels is an image with none
	running map[string]bool
	calls   [][]string
}

func newFakeDocker() *fakeDocker {
	return &fakeDocker{labels: map[string]map[string]string{}, running: map[string]bool{}}
}

func (d *fakeDocker) Run(_ context.Context, _ string, args ...string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, args)
	switch {
	case len(args) > 2 && args[0] == "image" && args[1] == "inspect":
		l, ok := d.labels[args[len(args)-1]]
		if !ok {
			return "", errors.New("no such image")
		}
		out, _ := json.Marshal(l)
		return string(out) + "\n", nil
	case len(args) > 0 && args[0] == "build":
		d.build(args)
		return "", nil
	case len(args) > 0 && args[0] == "ps":
		if d.running[strings.TrimPrefix(args[len(args)-1], "ancestor=")] {
			return "c0ffee\n", nil
		}
		return "", nil
	}
	return "", errors.New("unexpected docker " + strings.Join(args, " "))
}

// build keeps the labels a docker build gives its image.
func (d *fakeDocker) build(args []string) {
	labels := map[string]string{}
	var name string
	for i := 1; i < len(args)-1; i++ {
		switch args[i] {
		case "--label":
			k, v, _ := strings.Cut(args[i+1], "=")
			labels[k] = v
		case "-t":
			name = args[i+1]
		}
	}
	d.labels[name] = labels
}

func (d *fakeDocker) builds() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(d.calls), func(c []string) bool { return c[0] != "build" }))
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func stack(t *testing.T) Image {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"Dockerfile": "FROM alpine\nCOPY . /afm\n", "bin/check.sh": "echo v1\n", "launch.sh": "run\n"})
	return Image{Stack: "web", Name: "afm-web:1", Dir: dir}
}

// A file of the build folder edited after the image's build makes it
// stale, naming that file and the one command that rebuilds it;
// rebuilding records the folder as it is, so it is stale no longer.
func TestCheckNamesFilesChangedSinceTheBuild(t *testing.T) {
	ctx := context.Background()
	d, img := newFakeDocker(), stack(t)
	if err := Rebuild(ctx, d, img); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	s, err := Check(ctx, d, img)
	if err != nil || s.Stale {
		t.Fatalf("Check after a build = %+v, %v; want not stale", s, err)
	}
	writeTree(t, img.Dir, map[string]string{"bin/check.sh": "echo v2\n", "new.sh": "x\n"})
	if err := os.Remove(filepath.Join(img.Dir, "launch.sh")); err != nil {
		t.Fatal(err)
	}
	s, err = Check(ctx, d, img)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !s.Stale || !s.Recorded || !reflect.DeepEqual(s.Changed, []string{"bin/check.sh", "launch.sh", "new.sh"}) {
		t.Errorf("Check = %+v; want stale with bin/check.sh, launch.sh and new.sh changed", s)
	}
	if !strings.HasPrefix(s.Command, "docker build ") || !strings.Contains(s.Command, "-t afm-web:1") ||
		!strings.HasSuffix(s.Command, " "+img.Dir) || !strings.Contains(s.Command, LabelDigest+"=") {
		t.Errorf("Command = %q; want the docker build of afm-web:1 from %s with its digest label", s.Command, img.Dir)
	}
	if err := Rebuild(ctx, d, img); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if s, err = Check(ctx, d, img); err != nil || s.Stale {
		t.Errorf("Check after the rebuild = %+v, %v; want not stale", s, err)
	}
}

// The command afm prints records the same digest a build by afm does, so
// an operator who runs it by hand leaves the image current.
func TestCommandRecordsTheDigest(t *testing.T) {
	ctx := context.Background()
	d, img := newFakeDocker(), stack(t)
	d.labels[img.Name] = nil
	s, err := Check(ctx, d, img)
	if err != nil {
		t.Fatal(err)
	}
	args := splitCommand(t, s.Command)
	if _, err := d.Run(ctx, "", args[1:]...); err != nil {
		t.Fatal(err)
	}
	if s, err = Check(ctx, d, img); err != nil || s.Stale {
		t.Errorf("Check after the printed command ran = %+v, %v; want not stale", s, err)
	}
}

// splitCommand undoes quote's single quotes, as a shell would.
func splitCommand(t *testing.T, cmd string) []string {
	t.Helper()
	var out []string
	var cur strings.Builder
	in, started := false, false
	for _, r := range cmd {
		switch {
		case r == '\'':
			in, started = !in, true
		case r == ' ' && !in:
			if started {
				out = append(out, cur.String())
			}
			cur.Reset()
			started = false
		default:
			cur.WriteRune(r)
			started = true
		}
	}
	if started {
		out = append(out, cur.String())
	}
	return out
}

// An image built before afm recorded digests is stale, with no files
// named, so existing setups learn their state.
func TestCheckTakesAnImageWithNoDigestAsStale(t *testing.T) {
	d, img := newFakeDocker(), stack(t)
	d.labels[img.Name] = map[string]string{"maintainer": "x"}
	s, err := Check(context.Background(), d, img)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Stale || s.Recorded || len(s.Changed) != 0 {
		t.Errorf("Check = %+v; want stale, nothing recorded, no files named", s)
	}
}

// An image not in Docker at all is setup's to report, not stale.
func TestCheckSaysWhenTheImageIsMissing(t *testing.T) {
	d, img := newFakeDocker(), stack(t)
	s, err := Check(context.Background(), d, img)
	if err != nil || s.Stale || !s.Missing {
		t.Errorf("Check = %+v, %v; want missing and not stale", s, err)
	}
}

// With auto-rebuild on, a stale image is rebuilt before the stack starts;
// with it off it is left as it is.
func TestGuardRebuildsOnlyWhenAutoRebuildIsOn(t *testing.T) {
	ctx := context.Background()
	for _, auto := range []bool{true, false} {
		d, img := newFakeDocker(), stack(t)
		d.labels[img.Name] = nil
		g := &Guard{Docker: d, Image: img, Auto: auto}
		got, err := g.Before(ctx)
		if err != nil {
			t.Fatalf("auto %v: Before: %v", auto, err)
		}
		if auto && (!got.Rebuilt || d.builds() != 1) {
			t.Errorf("auto on: Before = %+v with %d builds; want one rebuild", got, d.builds())
		}
		if !auto && (got.Rebuilt || d.builds() != 0 || !got.State.Stale) {
			t.Errorf("auto off: Before = %+v with %d builds; want stale and no build", got, d.builds())
		}
		if s, _ := Check(ctx, d, img); s.Stale == auto {
			t.Errorf("auto %v: stale after Before = %v", auto, s.Stale)
		}
	}
}

// A stack already running keeps its image: auto-rebuild waits while a
// container of the image runs, and a rebuild only builds, never stopping,
// removing or recreating a container.
func TestARunningStackIsUntouchedByARebuild(t *testing.T) {
	ctx := context.Background()
	d, img := newFakeDocker(), stack(t)
	d.labels[img.Name] = nil
	d.running[img.Name] = true
	got, err := (&Guard{Docker: d, Image: img, Auto: true}).Before(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Rebuilt || !got.Waited || d.builds() != 0 {
		t.Errorf("Before with a stack running = %+v, %d builds; want it to wait and build nothing", got, d.builds())
	}
	if err := Rebuild(ctx, d, img); err != nil {
		t.Fatal(err)
	}
	for _, c := range d.calls {
		if !slices.Contains([]string{"image", "build", "ps"}, c[0]) {
			t.Errorf("a rebuild ran docker %s; it may only read images and build", strings.Join(c, " "))
		}
	}
}
