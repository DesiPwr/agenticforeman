package release

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ErrWebToolsMissing means Node or npm is not installed, so the web UI
// cannot be built.
var ErrWebToolsMissing = errors.New("the web UI needs Node.js and npm to build")

// The line afm version prints about the web UI. checkVersion reads it back
// from a fresh build, so the two must stay the same.
const (
	UIBuiltIn    = "web UI: built in"
	UINotBuiltIn = "web UI: not built in"
)

// WebBuilder builds the web UI in a clean clone of a tag, writing it into
// internal/webui/dist for the go build after it to embed. Ready says whether
// its tools are installed, before anything is fetched or built.
type WebBuilder interface {
	Ready() error
	Build(ctx context.Context, src string) error
}

// NPM is the web build make web runs: npm ci, then npm run build, in web/.
// A fresh clone's dist holds only .gitkeep, so there is no old build to clear.
type NPM struct {
	Node string   // default "node"
	NPM  string   // default "npm"
	Env  []string // default the process's own
}

// Ready finds node and npm.
func (n NPM) Ready() error {
	tools := []struct{ name, bin string }{{"node", or(n.Node, "node")}, {"npm", or(n.NPM, "npm")}}
	for _, t := range tools {
		if _, err := exec.LookPath(t.bin); err != nil {
			return fmt.Errorf("%s not found (%s): %w", t.name, t.bin, ErrWebToolsMissing)
		}
	}
	return nil
}

// Build runs npm ci and npm run build in src/web.
func (n NPM) Build(ctx context.Context, src string) error {
	env := n.Env
	if env == nil {
		env = os.Environ()
	}
	for _, args := range [][]string{{"ci"}, {"run", "build"}} {
		//nolint:gosec // G204: the configured npm with afm's own arguments.
		cmd := exec.CommandContext(ctx, or(n.NPM, "npm"), args...)
		cmd.Dir = filepath.Join(src, "web")
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("npm %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
