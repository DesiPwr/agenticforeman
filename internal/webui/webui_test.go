package webui

import (
	"errors"
	"io/fs"
	"os"
	"testing"
	"testing/fstest"
)

func TestBuiltNeedsAnIndex(t *testing.T) {
	tests := []struct {
		name string
		fsys fstest.MapFS
		want bool
	}{
		{"no web build", fstest.MapFS{"dist/.gitkeep": {}}, false},
		{"a web build", fstest.MapFS{"dist/index.html": {Data: []byte("<html>")}, "dist/assets/a.js": {}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := built(tt.fsys)
			if (got != nil) != tt.want {
				t.Fatalf("built = %v, want an app: %v", got, tt.want)
			}
			if got == nil {
				return
			}
			if _, err := fs.Stat(got, "index.html"); err != nil {
				t.Fatalf("the app's root has no index.html: %v", err)
			}
		})
	}
}

// Files is the app exactly when make web has written one here.
func TestFilesMatchesTheWebBuild(t *testing.T) {
	_, err := os.Stat("dist/index.html")
	onDisk := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if got := Files() != nil; got != onDisk {
		t.Fatalf("Files() has an app: %v; dist/index.html exists: %v", got, onDisk)
	}
}
