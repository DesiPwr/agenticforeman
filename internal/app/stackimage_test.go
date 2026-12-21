package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/stackimage"
)

// imageDocker is the docker CLI as far as stack images go: each image's
// labels, the images with a container running, and each command given.
type imageDocker struct {
	mu      sync.Mutex
	labels  map[string]map[string]string
	running map[string]bool
	calls   []string
}

func newImageDocker() *imageDocker {
	return &imageDocker{labels: map[string]map[string]string{}, running: map[string]bool{}}
}

func (d *imageDocker) Run(_ context.Context, _ string, args ...string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, strings.Join(args, " "))
	switch args[0] {
	case "image":
		l, ok := d.labels[args[len(args)-1]]
		if !ok {
			return "", errors.New("no such image")
		}
		out, _ := json.Marshal(l)
		return string(out), nil
	case "build":
		labels := map[string]string{}
		for i := 1; i < len(args)-1; i++ {
			if args[i] == "--label" {
				k, v, _ := strings.Cut(args[i+1], "=")
				labels[k] = v
			}
		}
		d.labels[args[len(args)-2]] = labels
		return "", nil
	case "ps":
		if d.running[strings.TrimPrefix(args[len(args)-1], "ancestor=")] {
			return "c0ffee\n", nil
		}
		return "", nil
	}
	return "", errors.New("unexpected docker " + strings.Join(args, " "))
}

func (d *imageDocker) builds() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(d.calls), func(c string) bool { return !strings.HasPrefix(c, "build ") }))
}

// imagePack is a pack whose web stack's check-runner image afm-web:1 is
// built from its stacks/web folder.
func imagePack(t *testing.T, auto bool) pack.Pack {
	t.Helper()
	dir := t.TempDir()
	build := filepath.Join(dir, "stacks", "web")
	for name, body := range map[string]string{"Dockerfile": "FROM alpine\n", "check.sh": "echo v1\n", "launch.sh": "run\n"} {
		if err := os.MkdirAll(build, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(build, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return pack.Pack{Dir: dir, Tracker: pack.Tracker{Kind: pack.KindLinear, Team: "J"}, Stacks: []pack.Recipe{{
		Name: "web", Repo: "acme/web", Compose: []string{"c.yaml"}, Image: "afm-web:1", ImageBuild: build, AutoRebuild: auto}}}
}

func imageBackend(t *testing.T, p pack.Pack, d *imageDocker) *backend {
	t.Helper()
	path := filepath.Join(t.TempDir(), "afm.db")
	st := seededStore(t, path)
	return newBackend(st, backendConfig{StorePath: path, Pack: p, ImageDocker: d})
}

func staleItems(t *testing.T, b *backend) []api.FeedItem {
	t.Helper()
	f, err := b.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(f.Items, func(it api.FeedItem) bool { return it.Kind != inboxStaleImage })
}

// A stack folder edited after the image's build raises one Needs you item
// naming the stack, the image, the changed file and the command that
// rebuilds it, with a Rebuild action; rebuilding clears it.
func TestAStaleStackImageRaisesAnItemThatRebuildClears(t *testing.T) {
	ctx := context.Background()
	p, d := imagePack(t, false), newImageDocker()
	img := stackimage.Image{Stack: "web", Name: "afm-web:1", Dir: p.Stacks[0].ImageBuild}
	if err := stackimage.Rebuild(ctx, d, img); err != nil {
		t.Fatal(err)
	}
	b := imageBackend(t, p, d)
	if got := staleItems(t, b); len(got) != 0 {
		t.Fatalf("items for an image built from the folder as it is: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(img.Dir, "check.sh"), []byte("echo v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.images.forget()
	got := staleItems(t, b)
	if len(got) != 1 {
		t.Fatalf("stale image items = %+v, want one", got)
	}
	it := got[0]
	for _, want := range []string{"web", "afm-web:1", "check.sh", "docker build ", img.Dir} {
		if !strings.Contains(it.Title+"\n"+it.Details, want) {
			t.Errorf("item %q / %q does not name %q", it.Title, it.Details, want)
		}
	}
	if !strings.Contains(it.Details, "Changed since its build: check.sh\n") {
		t.Errorf("item does not name check.sh alone as changed: %q", it.Details)
	}
	if len(it.Options) != 1 || it.Options[0].ID != optionRebuild {
		t.Fatalf("options = %+v, want one Rebuild", it.Options)
	}
	if again := staleItems(t, b); len(again) != 1 {
		t.Errorf("a second read has %d items, want the one", len(again))
	}
	res, err := b.TakeFeedOption(ctx, it, optionRebuild, "", "n")
	if err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if !strings.Contains(res, "afm-web:1") {
		t.Errorf("Rebuild said %q, want it to name the image", res)
	}
	if got := staleItems(t, b); len(got) != 0 {
		t.Errorf("items after the rebuild: %+v", got)
	}
}

// An image with no recorded digest, built before afm recorded one, is
// stale once, with the same item: one, however often afm looks.
func TestAnImageWithNoDigestRaisesTheItemOnce(t *testing.T) {
	ctx := context.Background()
	p, d := imagePack(t, false), newImageDocker()
	d.labels["afm-web:1"] = nil
	b := imageBackend(t, p, d)
	b.checkImagesAtStart(ctx)
	guard := stackImageGuard(p, cli.RunOptions{GitHubRepo: "acme/web", StackImage: "afm-web:1"}, d)
	before := beforeStack(guard, func(context.Context, string, string, string) {}, b.cfg.Log)
	before(ctx, "DEV-1")
	before(ctx, "DEV-2")
	b.images.forget()
	got := staleItems(t, b)
	if len(got) != 1 || !strings.Contains(got[0].Details, "before afm recorded") {
		t.Fatalf("items = %+v; want one saying the image was built before afm recorded its folder", got)
	}
	if _, err := b.TakeFeedOption(ctx, got[0], optionRebuild, "", "n"); err != nil {
		t.Fatal(err)
	}
	if got := staleItems(t, b); len(got) != 0 {
		t.Errorf("items after the rebuild: %+v", got)
	}
}

// With auto-rebuild on, the next stack start rebuilds a stale image first
// and says so on the ticket; with it off it does not.
func TestAutoRebuildRebuildsBeforeTheNextStackStarts(t *testing.T) {
	for _, auto := range []bool{true, false} {
		p, d := imagePack(t, auto), newImageDocker()
		d.labels["afm-web:1"] = nil
		var kinds []string
		guard := stackImageGuard(p, cli.RunOptions{GitHubRepo: "acme/web", StackImage: "afm-web:1"}, d)
		beforeStack(guard, func(_ context.Context, key, kind, _ string) { kinds = append(kinds, key+" "+kind) }, nil)(context.Background(), "DEV-1")
		if auto && (d.builds() != 1 || !slices.Equal(kinds, []string{"DEV-1 " + eventStackImage})) {
			t.Errorf("auto on: %d builds, events %v; want one build, recorded on DEV-1", d.builds(), kinds)
		}
		if !auto && d.builds() != 0 {
			t.Errorf("auto off: %d builds, want none", d.builds())
		}
	}
}

// A stack already running keeps its image: auto-rebuild waits for it, and
// the Rebuild action only builds, leaving its containers alone. Its later
// in-stack checks keep the image too, as the sandbox pins each stack's
// runner to the image ID it started with (TestAStackPinsItsRunnerToTheImageItStartedWith).
func TestARunningStackKeepsItsImage(t *testing.T) {
	ctx := context.Background()
	p, d := imagePack(t, true), newImageDocker()
	d.labels["afm-web:1"] = nil
	d.running["afm-web:1"] = true
	guard := stackImageGuard(p, cli.RunOptions{GitHubRepo: "acme/web", StackImage: "afm-web:1"}, d)
	beforeStack(guard, func(context.Context, string, string, string) {}, nil)(ctx, "DEV-2")
	if d.builds() != 0 {
		t.Fatalf("auto-rebuild built %d times while a stack of the image runs; want none", d.builds())
	}
	b := imageBackend(t, p, d)
	got := staleItems(t, b)
	if len(got) != 1 {
		t.Fatalf("items = %+v, want one", got)
	}
	if _, err := b.TakeFeedOption(ctx, got[0], optionRebuild, "", "n"); err != nil {
		t.Fatal(err)
	}
	for _, c := range d.calls {
		if !strings.HasPrefix(c, "image inspect") && !strings.HasPrefix(c, "build ") && !strings.HasPrefix(c, "ps ") {
			t.Errorf("a rebuild ran docker %s; it may only read images and build", c)
		}
	}
}

// Inbox reads at once, one looking at the images again while another
// still reads the last look, share no memory (run with -race).
func TestImageItemsReadAtOnce(t *testing.T) {
	ctx := context.Background()
	p, d := imagePack(t, false), newImageDocker()
	d.labels["afm-web:1"] = nil
	b := imageBackend(t, p, d)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				b.images.forget()
				for _, it := range b.imageItems(ctx) {
					if it.Subject != "afm-web:1" {
						t.Errorf("item for %q", it.Subject)
					}
				}
			}
		}()
	}
	wg.Wait()
}

// Only the pack's own image gets a guard: a run naming another image, or a
// recipe the pack does not build, has none.
func TestStackImageGuardOnlyForThePacksBuiltImage(t *testing.T) {
	p, d := imagePack(t, false), newImageDocker()
	if g := stackImageGuard(p, cli.RunOptions{GitHubRepo: "acme/web", StackImage: "golang:1.25"}, d); g != nil {
		t.Error("a run naming its own image got the recipe's guard")
	}
	if g := stackImageGuard(p, cli.RunOptions{GitHubRepo: "acme/other", StackImage: "afm-web:1"}, d); g != nil {
		t.Error("a repo with no recipe got a guard")
	}
	p.Stacks[0].ImageBuild = ""
	if g := stackImageGuard(p, cli.RunOptions{GitHubRepo: "acme/web", StackImage: "afm-web:1"}, d); g != nil {
		t.Error("a recipe the pack does not build got a guard")
	}
	if beforeStack(nil, nil, nil) != nil {
		t.Error("no guard should leave the sandbox with no BeforeStack")
	}
}
