package runtime

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"testing"
)

// TestRolesRunOnlyThroughRuntime guards that the packages running builders,
// QA and the reviewer reach agents only through this package, so another
// runtime can run those roles. Their tests are held to it too, so a fake
// builder is a fake runtime and not a fake Claude CLI.
func TestRolesRunOnlyThroughRuntime(t *testing.T) {
	const banned = "github.com/DesiPwr/agenticforeman/internal/claudecli"
	for _, dir := range []string{"../review", "../scheduler"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("list %s: %v (%d files)", dir, err, len(files))
		}
		for _, f := range files {
			for _, path := range imports(t, f) {
				if path == banned {
					t.Errorf("%s imports %s; use internal/runtime instead", f, path)
				}
			}
		}
	}
}

func imports(t *testing.T, file string) []string {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, imp := range parsed.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return paths
}
