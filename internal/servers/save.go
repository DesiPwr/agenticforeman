package servers

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Save writes s as its [servers.<name>] section of the file at path,
// replacing the section it had and keeping every other line as written.
// Paths under home are written with ~. The file is checked before it is
// kept, so a save never leaves one afm cannot read.
func Save(path, home string, s Server) error {
	if s.Name == "" || s.Addr == "" {
		return fmt.Errorf("save server %q: a server needs a name and an addr", s.Name)
	}
	data, err := os.ReadFile(path) //nolint:gosec // G304: the operator's own file
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	text := replaceSection(string(data), s.Name, section(s, home))
	if _, err := parse(text, home); err != nil {
		return fmt.Errorf("save server %q: %w", s.Name, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	return replaceFile(path, text)
}

// replaceFile replaces path with text by renaming a written copy over it,
// so a reader never sees half a file.
func replaceFile(path, text string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".servers-*.toml")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.WriteString(text); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// section is s's lines, ending in a newline.
func section(s Server, home string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[servers.%s]\n", s.Name)
	pairs := [][2]string{
		{"addr", s.Addr}, {"token_file", tilde(s.TokenFile, home)}, {"pack", tilde(s.Pack, home)},
		{"store", tilde(s.Store, home)}, {"env_file", tilde(s.EnvFile, home)},
		{"bin", tilde(s.Bin, home)}, {"channel", s.Channel},
	}
	if s.FollowEvery > 0 {
		pairs = append(pairs, [2]string{"follow_every", s.FollowEvery.String()})
	}
	if s.PlanAge > 0 {
		pairs = append(pairs, [2]string{"plan_age", s.PlanAge.String()})
	}
	for _, p := range pairs {
		if p[1] != "" {
			fmt.Fprintf(&b, "%s = %s\n", p[0], strconv.Quote(p[1]))
		}
	}
	return b.String()
}

// tilde writes a path under home with ~, as an operator would.
func tilde(path, home string) string {
	if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok && home != "" {
		return "~/" + filepath.ToSlash(rest)
	}
	return path
}

// replaceSection puts block in place of the [servers.<name>] section of
// text, or after the rest when there is none. A section runs to the next
// header; blank and comment lines just before that header stay with it.
func replaceSection(text, name, block string) string {
	lines := strings.Split(text, "\n")
	start := -1
	for i, l := range lines {
		if strings.TrimSpace(stripComment(l)) == "[servers."+name+"]" {
			start = i
			break
		}
	}
	if start < 0 {
		text = strings.TrimRight(text, "\n")
		if text == "" {
			return block
		}
		return text + "\n\n" + block
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "[") {
			end = i
			break
		}
	}
	for end > start+1 && isBlankOrComment(lines[end-1]) {
		end--
	}
	out := strings.Join(lines[:start], "\n")
	if start > 0 {
		out += "\n"
	}
	rest := strings.Join(lines[end:], "\n")
	if strings.TrimSpace(rest) == "" {
		return out + block
	}
	return out + block + rest
}

func isBlankOrComment(l string) bool {
	return strings.TrimSpace(stripComment(l)) == ""
}

// stripComment drops a # comment that is not inside a quoted value.
func stripComment(l string) string {
	inQuote := false
	for i, r := range l {
		switch {
		case r == '"':
			inQuote = !inQuote
		case r == '#' && !inQuote:
			return l[:i]
		}
	}
	return l
}
