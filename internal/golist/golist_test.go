package golist

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// write puts files (path to content) under dir.
func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// repo is a clone with two modules: svc, whose lock package's tests import
// db only under the integration tag, and tools, apart.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"svc/go.mod":                         "module example.com/svc\n\ngo 1.22\n",
		"svc/internal/db/db.go":              "package db\n\nimport _ \"embed\"\n\n//go:embed schema.txt\nvar Schema string\n",
		"svc/internal/db/schema.txt":         "tables\n",
		"svc/internal/lock/lock.go":          "package lock\n\nfunc Lock() bool { return true }\n",
		"svc/internal/lock/lock_it_test.go":  "//go:build integration\n\npackage lock\n\nimport (\n\t\"testing\"\n\n\t\"example.com/svc/internal/db\"\n)\n\nfunc TestLock(t *testing.T) { _ = db.Schema }\n",
		"svc/internal/other/other.go":        "package other\n",
		"svc/internal/other/other_test.go":   "package other\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) {}\n",
		"tools/go.mod":                       "module \"example.com/tools\"\n\ngo 1.22\n",
		"tools/cmd/x/main.go":                "package main\n\nfunc main() {}\n",
		"svc/node_modules/junk/go.mod":       "module example.com/svc/internal/lock\n",
		"svc/internal/other/testdata/a.json": "{}\n",
	})
	return dir
}

func TestTestReachFollowsTheTestsImportsUnderTheirBuildTags(t *testing.T) {
	t.Parallel()
	r := Repo{Dir: repo(t)}
	got, err := r.TestReach(context.Background(), "example.com/svc/internal/lock")
	if err != nil {
		t.Fatalf("TestReach: %v", err)
	}
	for _, want := range []string{"svc/internal/lock", "svc/internal/db"} {
		if !slices.Contains(got.Dirs, want) {
			t.Errorf("Dirs = %q, want %q among them", got.Dirs, want)
		}
	}
	if slices.Contains(got.Dirs, "svc/internal/other") {
		t.Errorf("Dirs = %q, want no package the tests do not import", got.Dirs)
	}
	if !slices.Contains(got.Files, "svc/internal/db/schema.txt") {
		t.Errorf("Files = %q, want the embedded schema.txt", got.Files)
	}
	for _, d := range got.Dirs {
		if filepath.IsAbs(d) {
			t.Errorf("Dirs hold %q, want only directories in the clone, relative to it", d)
		}
	}
}

func TestTestReachRefusesWhatItCannotPlace(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	for _, tc := range []struct{ name, pkg string }{
		{"no module holds it", "example.com/elsewhere/x"},
		{"no such package in its module", "example.com/svc/internal/gone"},
		{"empty", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := (Repo{Dir: dir}).TestReach(context.Background(), tc.pkg); err == nil {
				t.Errorf("TestReach(%q) = nil error, want one", tc.pkg)
			}
		})
	}
}

func TestModulesReadsQuotedPathsAndSkipsDependencyFolders(t *testing.T) {
	t.Parallel()
	mods, err := modules(repo(t))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range mods {
		got[m.path] = filepath.Base(m.dir)
	}
	want := map[string]string{"example.com/svc": "svc", "example.com/tools": "tools"}
	if len(got) != len(want) || got["example.com/svc"] != "svc" || got["example.com/tools"] != "tools" {
		t.Errorf("modules = %v, want %v (node_modules skipped)", got, want)
	}
}

func TestBuildTags(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		src  string
		want []string
	}{
		{"none", "package a\n", nil},
		{"one", "//go:build integration\n\npackage a\n", []string{"integration"}},
		{"expression, negated tags left out", "//go:build (integration || e2e) && !windows\n\npackage a\n", []string{"e2e", "integration"}},
		{"Go versions left out", "//go:build go1.22 && smoke\n\npackage a\n", []string{"smoke"}},
		{"after the package clause is not a constraint", "package a\n\n//go:build later\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := buildTags(tc.src); !slices.Equal(got, tc.want) {
				t.Errorf("buildTags = %q, want %q", got, tc.want)
			}
		})
	}
}
