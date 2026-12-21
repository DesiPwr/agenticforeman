package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// composeConfig answers docker compose config with out, as Docker would
// after resolving a recipe's files.
type composeConfig struct {
	out   string
	calls int
}

func (c *composeConfig) Run(context.Context, string, ...string) (string, error) {
	c.calls++
	return c.out, nil
}

func TestPackCheckChecksStackRecipes(t *testing.T) {
	t.Parallel()
	const good = `{"services":{"db":{"image":"postgres","ports":[{"target":5432}]}}}`
	const bad = `{"services":{"db":{"image":"postgres","privileged":true,"ports":[{"target":5432,"published":"5432"}]}}}`
	tests := []struct {
		name, compose, config string
		want                  []string // what the failure says; none means it passes
	}{
		{name: "passes", compose: "stacks/web/compose.yaml", config: good},
		{name: "refused", compose: "stacks/web/compose.yaml", config: bad,
			want: []string{"[stacks.web]", "host port 5432", "privileged"}},
		{name: "a file is missing", compose: "stacks/web/gone.yaml", config: good, want: []string{"[stacks.web]", "gone.yaml"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			err := packCheck(context.Background(), recipeFilePack(t, tt.compose), noEnv, &composeConfig{out: tt.config}, &out)
			assertFailures(t, err, tt.want)
			if len(tt.want) == 0 && !strings.Contains(out.String(), "[stacks.web]") {
				t.Errorf("packCheck said %q; want its pass to name the recipe", out.String())
			}
		})
	}
}

// recipeFilePack is a file pack with a [stacks.web] recipe naming compose,
// and a stacks/web/compose.yaml for it to name.
func recipeFilePack(t *testing.T, compose string) string {
	t.Helper()
	dir := filePack(t, "\n[stacks.web]\nrepo = \"acme/web\"\ncompose = [\""+compose+"\"]\n")
	if err := os.MkdirAll(filepath.Join(dir, "stacks", "web"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stacks", "web", "compose.yaml"), []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A pack with no recipes never asks Docker, so it checks on a machine
// without it, as it did before recipes.
func TestPackCheckWithoutRecipesNeedsNoDocker(t *testing.T) {
	t.Parallel()
	d := &composeConfig{}
	var out bytes.Buffer
	if err := packCheck(context.Background(), filePack(t, ""), noEnv, d, &out); err != nil {
		t.Fatalf("packCheck: %v", err)
	}
	if d.calls != 0 {
		t.Errorf("docker was called %d times for a pack with no recipes", d.calls)
	}
}
