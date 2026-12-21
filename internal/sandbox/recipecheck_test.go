package sandbox

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckRecipeFiles(t *testing.T) {
	good := `{"services":{"db":{"image":"postgres","ports":[{"target":5432,"protocol":"tcp"}]},` +
		`"app":{"build":{"context":"/placeholder"},"network_mode":"service:db"}}}`
	tests := []struct {
		name    string
		config  string
		missing bool
		setup   string
		failed  error
		want    []string // what the failures say; none means it passes
	}{
		{name: "passes", config: good, setup: "app"},
		{name: "a file is missing", config: good, missing: true, want: []string{"missing.yaml"}},
		{name: "fixed host ports", config: sampleConfig, want: []string{"db publishes host port 5432", "app publishes host port 8080"}},
		{name: "host network", config: `{"services":{"db":{"image":"x","network_mode":"host"}}}`, want: []string{`db uses network_mode "host"`}},
		{name: "privileged", config: `{"services":{"db":{"image":"x","privileged":true}}}`, want: []string{"db is privileged"}},
		{name: "setup service missing", config: good, setup: "migrate", want: []string{"setup service migrate"}},
		{name: "no services", config: `{"services":{}}`, want: []string{"no services"}},
		{name: "does not resolve", failed: errors.New("undefined volume data"), want: []string{"does not resolve: undefined volume data"}},
		{name: "not JSON", config: "services:", want: []string{"read compose config"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "compose.yaml")
			writeFile(t, dir, "compose.yaml", "services: {}\n")
			files := []string{file}
			if tt.missing {
				files = append(files, filepath.Join(dir, "missing.yaml"))
			}
			d := &fakeDocker{config: tt.config, configErr: tt.failed}
			assertSays(t, CheckRecipe(context.Background(), d, files, tt.setup), tt.want)
		})
	}
}

// assertSays checks there is one failure for each of want, and that the
// failures together say each of them.
func assertSays(t *testing.T, errs []error, want []string) {
	t.Helper()
	got := errors.Join(errs...)
	if len(errs) != len(want) {
		t.Fatalf("CheckRecipe = %v, want %d failures: %q", got, len(want), want)
	}
	for _, w := range want {
		if !strings.Contains(got.Error(), w) {
			t.Errorf("CheckRecipe = %v, want it to say %q", got, w)
		}
	}
}

// The placeholder stands in for a worktree: Compose reads the files from
// it, with AFM_WORKTREE naming it.
func TestCheckRecipeResolvesWithAPlaceholderWorktree(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "compose.yaml", "services: {}\n")
	d := &fakeDocker{config: `{"services":{"db":{"image":"x"}}}`}
	if errs := CheckRecipe(context.Background(), d, []string{filepath.Join(dir, "compose.yaml")}, ""); len(errs) > 0 {
		t.Fatalf("CheckRecipe = %v", errs)
	}
	i := slices.Index(d.configArgs, "--project-directory")
	if i < 0 {
		t.Fatalf("config args %q have no project directory", d.configArgs)
	}
	if want := WorktreeVar + "=" + d.configArgs[i+1]; !slices.Equal(d.configEnv, []string{want}) {
		t.Errorf("config environment = %q, want %s, the placeholder", d.configEnv, want)
	}
}
