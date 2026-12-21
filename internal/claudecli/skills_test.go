package claudecli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func touch(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSkillInstalled(t *testing.T) {
	config := t.TempDir()
	touch(t, filepath.Join(config, "skills", "mine", "SKILL.md"), "---\nname: mine\n---\n")
	touch(t, filepath.Join(config, "commands", "old-style.md"), "do it")
	// An installed plugin, in each shape of the installed plugins file.
	team := filepath.Join(t.TempDir(), "team")
	touch(t, filepath.Join(team, "skills", "req-review", "SKILL.md"), "x")
	other := filepath.Join(t.TempDir(), "other")
	touch(t, filepath.Join(other, "commands", "ticket-drafting.md"), "x")
	touch(t, filepath.Join(config, "plugins", "installed_plugins.json"), `{"version": 2, "plugins": {
		"team@market": [{"scope": "user", "installPath": "`+team+`"}],
		"other@market": {"installPath": "`+other+`"}}}`)
	// A pack's plugin, named by its manifest.
	packed := filepath.Join(t.TempDir(), "dir-name")
	touch(t, filepath.Join(packed, ".claude-plugin", "plugin.json"), `{"name": "packed"}`)
	touch(t, filepath.Join(packed, "skills", "draft", "SKILL.md"), "x")
	places := SkillPlaces{ConfigDir: config, PluginDirs: []string{packed}}

	for name, want := range map[string]bool{
		"mine": true, "old-style": true,
		"team:req-review": true, "req-review": true, "other:ticket-drafting": true,
		"packed:draft": true, "draft": true,
		"team:ticket-drafting": false, "dir-name:draft": false, "missing": false, "nobody:mine": false,
	} {
		if got := SkillInstalled(places, name); got != want {
			t.Errorf("SkillInstalled(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestSkillInstalledWithNothingInstalled(t *testing.T) {
	if SkillInstalled(SkillPlaces{ConfigDir: t.TempDir()}, "req-review") {
		t.Error("found a skill in an empty config")
	}
}

func TestSkillPlacesFor(t *testing.T) {
	env := map[string]string{"HOME": "/home/op"}
	if p := SkillPlacesFor(func(k string) string { return env[k] }, nil); p.ConfigDir != "/home/op/.claude" {
		t.Errorf("config dir = %q", p.ConfigDir)
	}
	env["CLAUDE_CONFIG_DIR"] = "/etc/claude"
	p := SkillPlacesFor(func(k string) string { return env[k] }, []string{"/pack/plugins/a"})
	if p.ConfigDir != "/etc/claude" || strings.Join(p.PluginDirs, ",") != "/pack/plugins/a" {
		t.Errorf("places = %+v", p)
	}
}
