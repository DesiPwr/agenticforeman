// Package stackimage tells when a stack's check-runner image is older than
// the pack folder it is built from, and rebuilds it. A build by
// afm, or by the command afm prints, labels the image with a digest of the
// folder's files and each file's own hash, so a later look at the folder
// can say which files changed since.
package stackimage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// The labels a build records on the image: the folder's digest, and each
// file's short hash as a JSON object by its slash path in the folder.
const (
	LabelDigest = "afm.build.digest"
	LabelFiles  = "afm.build.files"
)

// shortHash is how many hex digits of each file's hash the files label
// keeps: enough to tell an edit, short enough to keep the command readable.
const shortHash = 12

// Docker runs the docker CLI; sandbox.CLI() is one.
type Docker interface {
	Run(ctx context.Context, dir string, args ...string) (string, error)
}

// Image is one stack's check-runner image and the folder it is built from.
type Image struct {
	Stack string // the recipe's name, as [stacks.<name>]
	Name  string // the image, as name:tag
	Dir   string // the build folder, absolute
}

// State is how an image stands against its folder. Missing is an image not
// in the local Docker, which setup reports. Recorded is false for an image
// built without afm's labels, which is stale with no files named. Command
// is the one command that rebuilds it, recording the folder as it is.
type State struct {
	Image    Image
	Missing  bool
	Stale    bool
	Recorded bool
	Changed  []string
	Command  string
}

// Check compares the folder's files with those the image was built from.
func Check(ctx context.Context, d Docker, img Image) (State, error) {
	files, err := readFiles(img.Dir)
	if err != nil {
		return State{}, err
	}
	s := State{Image: img, Command: command(buildArgs(img, files))}
	out, err := d.Run(ctx, img.Dir, "image", "inspect", "--format", "{{json .Config.Labels}}", img.Name)
	if err != nil {
		s.Missing = true
		return s, nil //nolint:nilerr // an image docker cannot find is setup's to report
	}
	var labels map[string]string
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &labels); err != nil {
		return State{}, fmt.Errorf("read the labels of %s: %w", img.Name, err)
	}
	if labels[LabelDigest] == "" {
		s.Stale = true
		return s, nil
	}
	s.Recorded = true
	if labels[LabelDigest] == digest(files) {
		return s, nil
	}
	s.Stale = true
	var built map[string]string
	if err := json.Unmarshal([]byte(labels[LabelFiles]), &built); err != nil {
		return s, nil //nolint:nilerr // stale either way; no files can be named
	}
	s.Changed = changed(built, short(files))
	return s, nil
}

// Rebuild builds the image from its folder as it is now, recording its
// digest. Containers already running keep the image they started from.
func Rebuild(ctx context.Context, d Docker, img Image) error {
	files, err := readFiles(img.Dir)
	if err != nil {
		return err
	}
	if _, err := d.Run(ctx, img.Dir, buildArgs(img, files)...); err != nil {
		return fmt.Errorf("rebuild %s from %s: %w", img.Name, img.Dir, err)
	}
	return nil
}

// Running reports whether a container of the image runs.
func Running(ctx context.Context, d Docker, name string) (bool, error) {
	out, err := d.Run(ctx, "", "ps", "-q", "--filter", "ancestor="+name)
	if err != nil {
		return false, fmt.Errorf("list the containers of %s: %w", name, err)
	}
	return strings.TrimSpace(out) != "", nil
}

// Guard looks at one stack's image before each of its stacks starts, and
// with Auto rebuilds a stale one first while no stack of it runs.
type Guard struct {
	Docker Docker
	Image  Image
	Auto   bool
	mu     sync.Mutex // one look, and one rebuild, at a time
}

// Outcome is what a Guard found: the image's state when the stack starts,
// whether it rebuilt it, and whether it waited because a stack of it runs.
type Outcome struct {
	State   State
	Rebuilt bool
	Waited  bool
}

// Before checks the image and, when stale and Auto, rebuilds it unless a
// stack of it is running, which keeps its image untouched.
func (g *Guard) Before(ctx context.Context) (Outcome, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s, err := Check(ctx, g.Docker, g.Image)
	if err != nil || !s.Stale || !g.Auto {
		return Outcome{State: s}, err
	}
	running, err := Running(ctx, g.Docker, g.Image.Name)
	if err != nil {
		return Outcome{State: s}, err
	}
	if running {
		return Outcome{State: s, Waited: true}, nil
	}
	if err := Rebuild(ctx, g.Docker, g.Image); err != nil {
		return Outcome{State: s}, err
	}
	now, err := Check(ctx, g.Docker, g.Image)
	return Outcome{State: now, Rebuilt: true}, err
}

// readFiles is each regular file under dir, by slash path, with the hex
// SHA-256 of its content. Git's own folder is not part of a build.
func readFiles(dir string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && e.Name() == ".git" {
			return filepath.SkipDir
		}
		if !e.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err //nolint:wrapcheck // wrapped below with the folder
		}
		sum, err := hashFile(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = sum
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the build folder %s: %w", dir, err)
	}
	return out, nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a file of the pack's own build folder
	if err != nil {
		return "", err //nolint:wrapcheck // the walk names the folder
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err //nolint:wrapcheck // as above
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// digest is one hash of every file's path and content.
func digest(files map[string]string) string {
	h := sha256.New()
	for _, p := range slices.Sorted(maps.Keys(files)) {
		_, _ = fmt.Fprintf(h, "%s\x00%s\n", p, files[p])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func short(files map[string]string) map[string]string {
	out := make(map[string]string, len(files))
	for p, sum := range files {
		out[p] = sum[:shortHash]
	}
	return out
}

// changed are the paths added, removed or edited between two folders.
func changed(was, now map[string]string) []string {
	var out []string
	for p, sum := range now {
		if was[p] != sum {
			out = append(out, p)
		}
	}
	for p := range was {
		if _, ok := now[p]; !ok {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// buildArgs are the docker arguments that build img from its folder as
// files read it, with its labels.
func buildArgs(img Image, files map[string]string) []string {
	listed, _ := json.Marshal(short(files)) //nolint:errchkjson // a map of strings always marshals
	return []string{"build", "--label", LabelDigest + "=" + digest(files), "--label", LabelFiles + "=" + string(listed),
		"-t", img.Name, img.Dir}
}

// command is args as one docker command line, each argument quoted where
// a shell would read it otherwise.
func command(args []string) string {
	out := make([]string, 0, len(args)+1)
	for _, a := range append([]string{"docker"}, args...) {
		out = append(out, quote(a))
	}
	return strings.Join(out, " ")
}

func quote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:=,@+") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
