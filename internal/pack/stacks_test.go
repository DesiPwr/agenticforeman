package pack

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadReadsStackRecipes(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), `[tracker]
kind = "linear"
team = "J"

[stacks.pipelines]
repo = "acme/etl-jobs"
compose = ["stacks/pipelines/compose.yaml"]
setup_service = "app"
setup = "make migrate"
image = "python:3.12"
checks = ["pytest -m integration"]
test_command = "pytest {test}"
egress = true
builder_allow = ["Bash(uv *)"]

[stacks.web]
repo = "acme/web"
compose = ["/abs/compose.yaml"]
egress = false
`)
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	abs, _ := filepath.Abs(dir)
	want := []Recipe{
		{Name: "pipelines", Repo: "acme/etl-jobs", Compose: []string{filepath.Join(abs, "stacks", "pipelines", "compose.yaml")},
			SetupService: "app", Setup: "make migrate", Image: "python:3.12", Checks: []string{"pytest -m integration"},
			TestCommand: "pytest {test}", Egress: true, BuilderAllow: []string{"Bash(uv *)"}},
		{Name: "web", Repo: "acme/web", Compose: []string{"/abs/compose.yaml"}},
	}
	if !reflect.DeepEqual(p.Stacks, want) {
		t.Errorf("Stacks = %+v\nwant %+v", p.Stacks, want)
	}
	got, ok := p.Recipe("ACME/Web")
	if !ok || got.Name != "web" {
		t.Errorf("Recipe(ACME/Web) = %+v, %v; want the web recipe, as GitHub names are not case sensitive", got, ok)
	}
	if _, ok := p.Recipe("acme/other"); ok {
		t.Error("Recipe found one for a repo no recipe names")
	}
	if _, ok := Default().Recipe("acme/web"); ok {
		t.Error("the default pack has a recipe")
	}
}

func TestLoadRefusesBadStackRecipes(t *testing.T) {
	head := "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"
	tests := []struct {
		name, toml, want string
	}{
		{"no repo", "[stacks.a]\ncompose = [\"c.yaml\"]\n", "repo"},
		{"no compose", "[stacks.a]\nrepo = \"o/r\"\n", "compose"},
		{"unknown key", "[stacks.a]\nrepo = \"o/r\"\ncompose = [\"c.yaml\"]\nimage_name = \"x\"\n", `"image_name"`},
		{"egress not true or false", "[stacks.a]\nrepo = \"o/r\"\ncompose = [\"c.yaml\"]\negress = \"yes\"\n", "egress"},
		{"two recipes for one repo", "[stacks.a]\nrepo = \"o/r\"\ncompose = [\"c.yaml\"]\n[stacks.b]\nrepo = \"O/R\"\ncompose = [\"c.yaml\"]\n", "both"},
		{"no name", "[stacks]\nrepo = \"o/r\"\n", "stacks"},
		{"bool where a string goes", "[stacks.a]\nrepo = true\ncompose = [\"c.yaml\"]\n", "repo"},
		{"bool in the tracker", "[stacks.a]\nrepo = \"o/r\"\ncompose = [\"c.yaml\"]\n[ci]\nreviews = false\n", "reviews"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, FileName), head+tt.toml)
			_, err := Load(dir)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load = %v, want an error mentioning %s", err, tt.want)
			}
		})
	}
}

// A recipe's memory is its stack's expected peak, written as Docker and
// Compose write sizes.
func TestLoadReadsARecipesMemory(t *testing.T) {
	recipe := func(memory string) string {
		return "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[stacks.a]\nrepo = \"o/r\"\ncompose = [\"c.yaml\"]\nmemory = \"" + memory + "\"\n"
	}
	for in, want := range map[string]int64{
		"6g": 6 << 30, "5.5G": 5.5 * (1 << 30), "512m": 512 << 20, "512MiB": 512 << 20, "6GB": 6 << 30,
		"2048k": 2 << 20, "1073741824": 1 << 30,
	} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, FileName), recipe(in))
		p, err := Load(dir)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if p.Stacks[0].Memory != want {
			t.Errorf("memory %q = %d, want %d", in, p.Stacks[0].Memory, want)
		}
	}
	for _, bad := range []string{"lots", "6x", "-1g", "0", "g"} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, FileName), recipe(bad))
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "memory") {
			t.Errorf("memory %q: Load = %v, want an error naming memory", bad, err)
		}
	}
}

// A recipe's prepare commands run on the host in each new worktree before
// its builder starts, such as fetching a git-ignored file the tests need.
func TestLoadReadsARecipesPrepare(t *testing.T) {
	head := "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[stacks.a]\nrepo = \"o/r\"\ncompose = [\"c.yaml\"]\n"
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), head+"prepare = [\n  \"mkdir -p lib\",\n  \"curl -fsSL -o lib/x.jar https://example.com/x.jar\",\n]\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []string{"mkdir -p lib", "curl -fsSL -o lib/x.jar https://example.com/x.jar"}
	if !reflect.DeepEqual(p.Stacks[0].Prepare, want) {
		t.Errorf("Prepare = %q, want %q", p.Stacks[0].Prepare, want)
	}
	for name, bad := range map[string]string{"a string": "prepare = \"make\"\n", "a blank command": "prepare = [\"make\", \" \"]\n"} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, FileName), head+bad)
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "prepare") {
			t.Errorf("%s: Load = %v, want an error naming prepare", name, err)
		}
	}
}
