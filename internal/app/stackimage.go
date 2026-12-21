package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/stackimage"
)

// eventStackImage is the ticket event of its stack's image looked at
// before the stack started: stale or not, and rebuilt or not.
const eventStackImage = "stack_image"

// optionRebuild is the feed option that rebuilds a stale stack image.
const optionRebuild = "rebuild"

// inboxStaleImage is the inbox kind of a stack's check-runner image older
// than the pack folder it is built from; its Subject is the image, so its
// feed id is "stale_image:0:<image>", and its option rebuilds it.
const inboxStaleImage = "stale_image"

// imageEvery is how long one look at the stack images serves the inbox:
// each look runs docker once per image, and the inbox is read often.
const imageEvery = 30 * time.Second

// imageGuards gives each repo of a run the guard of its check-runner
// image, from the run's pack.
type imageGuards struct {
	pack   pack.Pack
	docker stackimage.Docker
}

// of is the guard of o's image, or nil.
func (g imageGuards) of(o cli.RunOptions) *stackimage.Guard {
	if g.docker == nil {
		return nil
	}
	return stackImageGuard(g.pack, o, g.docker)
}

// stackImageGuard is the guard of the check-runner image of o's repo, when
// its pack's recipe builds that image from a folder and the run uses it;
// nil otherwise, as for a run naming an image of its own.
func stackImageGuard(p pack.Pack, o cli.RunOptions, d stackimage.Docker) *stackimage.Guard {
	r, ok := p.Recipe(o.GitHubRepo)
	if !ok || r.ImageBuild == "" || r.Image != o.StackImage {
		return nil
	}
	return &stackimage.Guard{Docker: d, Image: recipeImage(r), Auto: r.AutoRebuild}
}

func recipeImage(r pack.Recipe) stackimage.Image {
	return stackimage.Image{Stack: r.Name, Name: r.Image, Dir: r.ImageBuild}
}

// beforeStack is a sandbox's BeforeStack for g: it looks at the image, and
// rebuilds it when g may, before the ticket's stack takes it, saying what
// it found on the ticket. A look that fails never holds the stack back.
// Nil with no guard.
func beforeStack(g *stackimage.Guard, record func(ctx context.Context, key, kind, body string), log *slog.Logger) func(context.Context, string) {
	if g == nil {
		return nil
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return func(ctx context.Context, key string) {
		got, err := g.Before(ctx)
		if err != nil {
			log.Warn("look at the stack's image", "ticket", key, "image", g.Image.Name, "err", err)
			return
		}
		if !got.Rebuilt && !got.State.Stale {
			return
		}
		body, _ := json.Marshal(struct { //nolint:errchkjson // strings and flags always marshal
			Image   string   `json:"image"`
			Stale   bool     `json:"stale"`
			Rebuilt bool     `json:"rebuilt"`
			Waited  bool     `json:"waited,omitempty"`
			Changed []string `json:"changed,omitempty"`
		}{g.Image.Name, got.State.Stale, got.Rebuilt, got.Waited, got.State.Changed})
		if got.Rebuilt {
			log.Info("rebuilt the stack's stale image before its stack started", "ticket", key, "image", g.Image.Name)
		}
		record(ctx, key, eventStackImage, string(body))
	}
}

// imageWatch is the server's last look at its packs' stack images.
type imageWatch struct {
	docker stackimage.Docker
	mu     sync.Mutex
	at     time.Time
	states []stackimage.State
}

// forget makes the next read look again, as after a rebuild.
func (w *imageWatch) forget() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.at = time.Time{}
}

// read is each image's state, looked at again when the last look is older
// than imageEvery. An image afm cannot look at is logged and left out.
func (w *imageWatch) read(ctx context.Context, imgs []stackimage.Image, log *slog.Logger) []stackimage.State {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.at.IsZero() && time.Since(w.at) < imageEvery {
		return w.states
	}
	// A new slice each look: earlier readers still range over the last one
	// after the lock is released, so it is never written again.
	states := make([]stackimage.State, 0, len(imgs))
	for _, img := range imgs {
		s, err := stackimage.Check(ctx, w.docker, img)
		if err != nil {
			log.Warn("look at a stack's image", "stack", img.Stack, "image", img.Name, "err", err)
			continue
		}
		states = append(states, s)
	}
	w.states, w.at = states, time.Now()
	return states
}

// packImages are the images the server's packs build from a folder: its
// own pack's and those of the projects it has read, each image once.
func (b *backend) packImages() []stackimage.Image {
	packs := []pack.Pack{b.cfg.Pack}
	b.packMu.Lock()
	for _, dir := range slices.Sorted(maps.Keys(b.packs)) {
		packs = append(packs, b.packs[dir])
	}
	b.packMu.Unlock()
	seen := map[string]bool{}
	var out []stackimage.Image
	for _, p := range packs {
		for _, r := range p.Stacks {
			if r.ImageBuild != "" && !seen[r.Image] {
				seen[r.Image] = true
				out = append(out, recipeImage(r))
			}
		}
	}
	return out
}

// checkImagesAtStart looks at the stack images as the server starts, so a
// stale one is in Needs you before any stack starts.
func (b *backend) checkImagesAtStart(ctx context.Context) {
	b.images.forget()
	for _, s := range b.images.read(ctx, b.packImages(), b.cfg.Log) {
		if s.Stale {
			b.cfg.Log.Warn("a stack's image is older than its pack folder", "stack", s.Image.Stack, "image", s.Image.Name,
				"changed", strings.Join(s.Changed, ", "))
		}
	}
}

// imageItems are the stack images older than their pack folder, one item
// each, saying what changed and the one command that rebuilds it.
func (b *backend) imageItems(ctx context.Context) []api.InboxItem {
	var out []api.InboxItem
	for _, s := range b.images.read(ctx, b.packImages(), b.cfg.Log) {
		if s.Stale {
			out = append(out, api.InboxItem{Kind: inboxStaleImage, Subject: s.Image.Name, Text: staleText(s)})
		}
	}
	return out
}

func staleText(s stackimage.State) string {
	head := fmt.Sprintf("Stack %s's image %s is older than its pack folder %s", s.Image.Stack, s.Image.Name, s.Image.Dir)
	what := "Changed since its build: " + strings.Join(s.Changed, ", ")
	switch {
	case !s.Recorded:
		what = "It was built before afm recorded what an image is built from, so afm cannot tell which files changed; rebuild it once so afm knows."
	case len(s.Changed) == 0:
		what = "afm cannot tell which files changed since its build."
	}
	return head + "\n" + what + "\nRebuild it with: " + s.Command +
		"\nStacks already running keep the image they started with."
}

// dressStaleImage says why a stale image waits on a person, and offers to
// rebuild it.
func dressStaleImage(fi *api.FeedItem) {
	fi.Why = "new stacks run the pack's old files until the image is rebuilt"
	fi.Options = []api.FeedOption{{ID: optionRebuild, Label: "Rebuild", Recommended: true,
		Why: "builds the image from the pack folder as it is now; stacks already running keep the image they started with"}}
}

// rebuildImage rebuilds the stale image a feed item names, from its pack
// folder as it is now. Running stacks keep the image they started with.
func (b *backend) rebuildImage(ctx context.Context, it api.FeedItem) (string, error) {
	name, _ := strings.CutPrefix(it.ID, inboxStaleImage+":0:")
	i := slices.IndexFunc(b.packImages(), func(img stackimage.Image) bool { return img.Name == name })
	if i < 0 {
		return "", fmt.Errorf("no pack builds the image %s: %w", name, api.ErrNotFound)
	}
	img := b.packImages()[i]
	defer b.images.forget()
	if err := stackimage.Rebuild(ctx, b.images.docker, img); err != nil {
		return "", fmt.Errorf("%w: %w", api.ErrConflict, err)
	}
	return fmt.Sprintf("rebuilt %s from %s", img.Name, img.Dir), nil
}
