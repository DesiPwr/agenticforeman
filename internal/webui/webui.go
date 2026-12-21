// Package webui holds the web app, as `make web` builds it into dist/. A
// checkout keeps only dist/.gitkeep there, so a binary built without the
// web build still compiles and serves the API alone.
package webui

import (
	"embed"
	"io/fs"
)

// dist is the embedded build. go:embed needs a package variable; nothing
// writes to it.
//
//go:embed all:dist
var dist embed.FS

// Files returns the built app with index.html at its root, or nil when
// this binary was built without it.
func Files() fs.FS {
	return built(dist)
}

func built(fsys fs.FS) fs.FS {
	sub, err := fs.Sub(fsys, "dist")
	if err != nil {
		return nil
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil
	}
	return sub
}
