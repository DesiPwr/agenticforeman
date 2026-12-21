package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// claudeProjects is what the operator's Claude config says of each folder
// Claude Code has been run in.
type claudeProjects struct {
	Projects map[string]struct {
		Trusted bool `json:"hasTrustDialogAccepted"`
	} `json:"projects"`
}

// trustedFolders are the folders the operator's Claude Code trusts, as its
// config in dir records them, in order. A config that cannot be read
// trusts none: the probe then runs where it did before.
func trustedFolders(dir string) []string {
	var c claudeProjects
	if err := readJSON(filepath.Join(dir, mcpConfigFile), &c); err != nil {
		return nil
	}
	var out []string
	for path, p := range c.Projects {
		if p.Trusted {
			out = append(out, filepath.Clean(path))
		}
	}
	slices.Sort(out)
	return out
}

// trustedIn reports whether dir is one of the trusted folders or inside
// one.
func trustedIn(dir string, trusted []string) bool {
	dir = filepath.Clean(dir)
	return slices.ContainsFunc(trusted, func(t string) bool {
		return dir == t || strings.HasPrefix(dir, t+string(filepath.Separator))
	})
}

// trustedProbeDir is where claude mcp get can check a server: the first of
// candidates Claude trusts, else the first trusted folder still on disk,
// else the first candidate. claude mcp get checks no server in a folder
// it does not trust, and says "not checked (folder not trusted)", so a
// probe from an untrusted clone showed a connected server as down.
func trustedProbeDir(candidates, trusted []string) string {
	for _, c := range candidates {
		if trustedIn(c, trusted) {
			return c
		}
	}
	for _, t := range trusted {
		if fi, err := os.Stat(t); err == nil && fi.IsDir() {
			return t
		}
	}
	return candidates[0]
}
