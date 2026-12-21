package pack

import (
	"path/filepath"
	"strings"
	"testing"
)

// A recipe names the folder its image is built from, so afm can tell when
// the image is older than the files it copies in, and may let
// afm rebuild a stale image on its own; that is off unless it says so.
func TestLoadReadsARecipesImageBuild(t *testing.T) {
	head := "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[stacks.a]\nrepo = \"o/r\"\ncompose = [\"c.yaml\"]\n"
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), head+"image = \"afm-a:1\"\nimage_build = \"stacks/a\"\nauto_rebuild = true\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	abs, _ := filepath.Abs(dir)
	r := p.Stacks[0]
	if r.ImageBuild != filepath.Join(abs, "stacks", "a") || !r.AutoRebuild {
		t.Errorf("ImageBuild, AutoRebuild = %q, %v; want %q, true", r.ImageBuild, r.AutoRebuild, filepath.Join(abs, "stacks", "a"))
	}

	dir = t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), head+"image = \"afm-a:1\"\nimage_build = \"stacks/a\"\n")
	if p, err = Load(dir); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if p.Stacks[0].AutoRebuild {
		t.Error("AutoRebuild is on with no auto_rebuild; it is off by default")
	}

	for name, bad := range map[string]struct{ toml, want string }{
		"no image":            {"image_build = \"stacks/a\"\n", "image_build needs image"},
		"blank":               {"image = \"x\"\nimage_build = \" \"\n", "image_build is blank"},
		"auto with no build":  {"image = \"x\"\nauto_rebuild = true\n", "auto_rebuild needs image_build"},
		"auto not true/false": {"image = \"x\"\nimage_build = \"s\"\nauto_rebuild = \"yes\"\n", "auto_rebuild"},
	} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, FileName), head+bad.toml)
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%s: Load = %v, want an error saying %q", name, err, bad.want)
		}
	}
}
