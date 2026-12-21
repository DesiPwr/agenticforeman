package claudecli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// SkillPlaces are where the operator's Claude Code finds skills: its
// config directory, for the operator's own skills and the plugins they
// installed, and the pack's plugin directories, passed with --plugin-dir.
type SkillPlaces struct {
	ConfigDir  string
	PluginDirs []string
}

// SkillPlacesFor is where the CLI looks, as getenv's CLAUDE_CONFIG_DIR or
// HOME says, plus the pack's plugin directories.
func SkillPlacesFor(getenv func(string) string, pluginDirs []string) SkillPlaces {
	dir := getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = filepath.Join(getenv("HOME"), ".claude")
	}
	return SkillPlaces{ConfigDir: dir, PluginDirs: pluginDirs}
}

// SkillInstalled reports whether name is a skill or command the CLI would
// find: the operator's own, or a plugin's. "plugin:skill" names a plugin's
// skill; a bare name may be the operator's or any plugin's. afm only looks
// for the skill's file, and never reads what is in it.
func SkillInstalled(p SkillPlaces, name string) bool {
	plugin, skill, qualified := strings.Cut(name, ":")
	if !qualified {
		skill = plugin
		if hasSkill(p.ConfigDir, skill) {
			return true
		}
	}
	for pname, root := range plugins(p) {
		if (!qualified || pname == plugin) && hasSkill(root, skill) {
			return true
		}
	}
	return false
}

// PluginProvides reports whether one of pluginDirs provides name, as
// SkillInstalled reads it but looking nowhere else: not the operator's own
// skills or installed plugins.
func PluginProvides(pluginDirs []string, name string) bool {
	plugin, skill, qualified := strings.Cut(name, ":")
	if !qualified {
		skill = plugin
	}
	for _, dir := range pluginDirs {
		if (!qualified || manifestName(dir) == plugin) && hasSkill(dir, skill) {
			return true
		}
	}
	return false
}

// hasSkill reports whether root holds skill as a skill or a command.
func hasSkill(root, skill string) bool {
	for _, path := range []string{filepath.Join(root, "skills", skill, "SKILL.md"), filepath.Join(root, "commands", skill+".md")} {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// plugins are the installed plugins' and the pack's, by name, each with
// its directory.
func plugins(p SkillPlaces) map[string]string {
	out := installed(p.ConfigDir)
	for _, dir := range p.PluginDirs {
		out[manifestName(dir)] = dir
	}
	return out
}

// installed reads the CLI's list of installed plugins. Its entries are
// keyed "plugin@marketplace" and hold one install, or a list of them, by
// version of the file; a file that cannot be read lists none.
func installed(configDir string) map[string]string {
	out := map[string]string{}
	data, err := os.ReadFile(filepath.Join(configDir, "plugins", "installed_plugins.json")) //nolint:gosec // the CLI's own list
	if err != nil {
		return out
	}
	var file struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if json.Unmarshal(data, &file) != nil {
		return out
	}
	type install struct {
		InstallPath string `json:"installPath"`
	}
	for key, raw := range file.Plugins {
		name, _, _ := strings.Cut(key, "@")
		var many []install
		if json.Unmarshal(raw, &many) != nil {
			var one install
			if json.Unmarshal(raw, &one) != nil {
				continue
			}
			many = []install{one}
		}
		for _, in := range many {
			if in.InstallPath != "" {
				out[name] = in.InstallPath
			}
		}
	}
	return out
}

// manifestName is the name a plugin's manifest gives it, or its
// directory's name when it has none.
func manifestName(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "plugin.json")) //nolint:gosec // the pack's own plugin
	if err == nil {
		var m struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(data, &m) == nil && m.Name != "" {
			return m.Name
		}
	}
	return filepath.Base(dir)
}
