// Package plan is the plan graph: which shared surfaces each ticket produces
// or consumes, which tickets are foundation work, which must not be built at
// the same time, and the order they are built in (docs/design.md, Planning).
// The architect, an agent, classifies; this package checks its replies and
// derives the rest in code.
package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// SurfaceMapDir is where surface maps live in a repo, relative to its root:
// one file per epic, or per ticket set when the plan names no epic, each
// reviewed with the plan it was proposed for.
const SurfaceMapDir = ".afm/surfaces"

// Where a plan's surface map came from, so a person approving it knows
// whether the architect looked again or a kept map was reused.
const (
	SurfacesFromFile      = "file"
	SurfacesFromArchitect = "architect"
)

// SurfaceMap is one kept map: the epic and tickets it was proposed for, and
// its surfaces. Path is its file relative to the repo, set when read or
// written. A map is reused only for tickets it was proposed for, so one
// epic's surfaces never classify another's.
type SurfaceMap struct {
	Epic     string
	Tickets  []string
	Surfaces []Surface
	Path     string
}

// Covers reports whether the map was proposed for every one of keys, and,
// when both name an epic, for the same epic.
func (m SurfaceMap) Covers(epic string, keys []string) bool {
	if m.Epic != "" && epic != "" && m.Epic != epic {
		return false
	}
	for _, k := range keys {
		if !slices.Contains(m.Tickets, k) {
			return false
		}
	}
	return true
}

// Surface is one entry of the surface map: code or schema more than one
// ticket may touch. Owner is the role that grants its leases, empty for the
// architect; an additive surface allows several lease holders. Docs marks
// a documentation surface, which is never held alone either (Exclusive);
// one whose paths are all documentation is taken as docs without it.
type Surface struct {
	// Repo is the repo it is in, owner/name; empty for the run's only repo.
	Repo     string   `json:"repo,omitempty"`
	Name     string   `json:"name"`
	Paths    []string `json:"paths"`
	Contract string   `json:"contract,omitempty"`
	Owner    string   `json:"owner,omitempty"`
	Additive bool     `json:"additive,omitempty"`
	Docs     bool     `json:"docs,omitempty"`
	// Design marks a surface that is a design others rely on: a contract,
	// interface, schema, migration order or behaviour. Only a design holds
	// its producers apart; a surface that is only shared files
	// lets them build at once and merge in order.
	Design bool `json:"design,omitempty"`
	// Symbols are the exact things in its paths tickets change or rely
	// on, finer than a module: functions, routes, types. A hold names them.
	Symbols []string `json:"symbols,omitempty"`
	// SharedAppend marks a surface whose every path is a file the pack
	// names as one every ticket appends to: it never holds anyone.
	SharedAppend bool `json:"shared_append,omitempty"`
	// Learned says why an earlier run's record changed how it holds, and
	// Unheld that its holds never paid off, so it holds nobody.
	Learned string `json:"learned,omitempty"`
	Unheld  bool   `json:"unheld,omitempty"`
}

// ReadSurfaceMaps reads every map kept in repo, in file name order. A repo
// with none returns none.
func ReadSurfaceMaps(repo string) ([]SurfaceMap, error) {
	paths, err := filepath.Glob(filepath.Join(repo, SurfaceMapDir, "*.toml"))
	if err != nil {
		return nil, fmt.Errorf("read surface maps: %w", err)
	}
	slices.Sort(paths)
	out := make([]SurfaceMap, 0, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path) //nolint:gosec // the operator's own repo
		if err != nil {
			return nil, fmt.Errorf("read surface map: %w", err)
		}
		m, err := ParseSurfaceMap(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		m.Path = SurfaceMapDir + "/" + filepath.Base(path)
		out = append(out, m)
	}
	return out, nil
}

// FindSurfaceMap is the kept map that covers keys for epic, preferring one
// kept for that very epic.
func FindSurfaceMap(maps []SurfaceMap, epic string, keys []string) (SurfaceMap, bool) {
	var found SurfaceMap
	ok := false
	for _, m := range maps {
		if !m.Covers(epic, keys) {
			continue
		}
		if m.Epic == epic {
			return m, true
		}
		if !ok {
			found, ok = m, true
		}
	}
	return found, ok
}

// WriteSurfaceMap keeps m in repo, replacing any map kept under the same
// name, and returns its path relative to the repo.
func WriteSurfaceMap(repo string, m SurfaceMap) (string, error) {
	rel := SurfaceMapDir + "/" + mapFileName(m)
	path := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return "", fmt.Errorf("write surface map: %w", err)
	}
	if err := os.WriteFile(path, []byte(FormatSurfaceMap(m)), 0o600); err != nil {
		return "", fmt.Errorf("write surface map: %w", err)
	}
	return rel, nil
}

// mapFileName names a map after its epic, or, with none, after its ticket
// set, so maps for different epics never replace one another.
func mapFileName(m SurfaceMap) string {
	if slug := fileSlug(m.Epic); slug != "" {
		return slug + ".toml"
	}
	keys := slices.Clone(m.Tickets)
	slices.Sort(keys)
	sum := sha256.Sum256([]byte(strings.Join(keys, " ")))
	return "tickets-" + hex.EncodeToString(sum[:])[:12] + ".toml"
}

// fileSlug is s in lower case letters and digits joined by -.
func fileSlug(s string) string {
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	return strings.Join(words, "-")
}

// FormatSurfaceMap writes m as a surface map file: the epic and tickets it
// was proposed for, then its surfaces.
func FormatSurfaceMap(m SurfaceMap) string {
	var b strings.Builder
	b.WriteString("# A surface map, proposed by afm's architect for the tickets below and reviewed with their plan.\n")
	if m.Epic != "" {
		fmt.Fprintf(&b, "epic = %s\n", strconv.Quote(m.Epic))
	}
	fmt.Fprintf(&b, "tickets = [%s]\n", quoteList(m.Tickets))
	b.WriteString(FormatSurfaces(m.Surfaces))
	return b.String()
}

func quoteList(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = strconv.Quote(s)
	}
	return strings.Join(quoted, ", ")
}

// FormatSurfaces writes surfaces as surface tables.
func FormatSurfaces(surfaces []Surface) string {
	var b strings.Builder
	for _, s := range surfaces {
		fmt.Fprintf(&b, "\n[surface.%s]\n", strconv.Quote(s.Name))
		fmt.Fprintf(&b, "paths = [%s]\n", quoteList(s.Paths))
		if s.Contract != "" {
			fmt.Fprintf(&b, "contract = %s\n", strconv.Quote(s.Contract))
		}
		if s.Owner != "" {
			fmt.Fprintf(&b, "owner = %s\n", strconv.Quote(s.Owner))
		}
		if s.Additive {
			b.WriteString("additive = true\n")
		}
		if s.Docs {
			b.WriteString("docs = true\n")
		}
		if s.Design {
			b.WriteString("design = true\n")
		}
		if len(s.Symbols) > 0 {
			fmt.Fprintf(&b, "symbols = [%s]\n", quoteList(s.Symbols))
		}
	}
	return b.String()
}

// ParseSurfaces reads a surface map. It understands the part of TOML the map
// uses (surface tables, strings, string lists and booleans, with comments)
// and refuses anything else, so a typo is an error rather than a surface
// silently left out. A full TOML library would be a dependency for this one
// small file.
func ParseSurfaces(data []byte) ([]Surface, error) {
	m, err := ParseSurfaceMap(data)
	if err != nil {
		return nil, err
	}
	if m.Epic != "" || m.Tickets != nil {
		return nil, errors.New("an epic or tickets outside a kept surface map")
	}
	return m.Surfaces, nil
}

// ParseSurfaceMap reads a kept surface map: the epic and tickets it was
// proposed for, before any table, then surfaces as ParseSurfaces reads them.
func ParseSurfaceMap(data []byte) (SurfaceMap, error) {
	p := &mapParser{lines: strings.Split(string(data), "\n"), seen: map[string]bool{}}
	for ; p.i < len(p.lines); p.i++ {
		if err := p.line(); err != nil {
			return SurfaceMap{}, fmt.Errorf("line %d: %w", p.i+1, err)
		}
	}
	for _, s := range p.out {
		if len(s.Paths) == 0 {
			return SurfaceMap{}, fmt.Errorf("surface %q has no paths", s.Name)
		}
	}
	p.m.Surfaces = p.out
	return p.m, nil
}

type mapParser struct {
	lines []string
	i     int
	m     SurfaceMap
	out   []Surface
	seen  map[string]bool
}

func (p *mapParser) text(i int) string { return strings.TrimSpace(stripComment(p.lines[i])) }

func (p *mapParser) line() error {
	line := p.text(p.i)
	switch {
	case line == "":
		return nil
	case strings.HasPrefix(line, "["):
		name, err := tableName(line)
		if err != nil {
			return err
		}
		if p.seen[name] {
			return fmt.Errorf("surface %q is named twice", name)
		}
		p.seen[name] = true
		p.out = append(p.out, Surface{Name: name})
		return nil
	}
	// A list may run over several lines, up to its closing bracket.
	for strings.Contains(line, "[") && !strings.HasSuffix(line, "]") && p.i+1 < len(p.lines) {
		p.i++
		line += " " + p.text(p.i)
	}
	if len(p.out) == 0 {
		return setHeader(&p.m, line)
	}
	return setKey(&p.out[len(p.out)-1], line)
}

// setHeader reads a key before the first table: only the epic and tickets
// a map was proposed for.
func setHeader(m *SurfaceMap, line string) error {
	key, value, ok := strings.Cut(line, "=")
	if !ok {
		return fmt.Errorf("%q is not key = value", line)
	}
	key, value = strings.TrimSpace(key), strings.TrimSpace(value)
	var err error
	switch key {
	case "epic":
		m.Epic, err = readWhole(value)
	case "tickets":
		m.Tickets, err = readList(value)
		if m.Tickets == nil {
			m.Tickets = []string{}
		}
	default:
		return fmt.Errorf("a key %q outside any [surface.\"name\"] table", key)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

func tableName(line string) (string, error) {
	inner, ok := strings.CutPrefix(line, "[surface.")
	if !ok || !strings.HasSuffix(inner, "]") {
		return "", fmt.Errorf("table %s is not [surface.\"name\"]", line)
	}
	name, rest, err := readString(strings.TrimSuffix(inner, "]"))
	if err != nil || strings.TrimSpace(rest) != "" || name == "" {
		return "", fmt.Errorf("table %s: the name must be one quoted string", line)
	}
	return name, nil
}

func setKey(s *Surface, line string) error {
	key, value, ok := strings.Cut(line, "=")
	if !ok {
		return fmt.Errorf("%q is not key = value", line)
	}
	key, value = strings.TrimSpace(key), strings.TrimSpace(value)
	var err error
	switch key {
	case "paths":
		s.Paths, err = readList(value)
	case "contract":
		s.Contract, err = readWhole(value)
	case "owner":
		s.Owner, err = readWhole(value)
	case "additive":
		s.Additive, err = strconv.ParseBool(value)
	case "docs":
		s.Docs, err = strconv.ParseBool(value)
	case "design":
		s.Design, err = strconv.ParseBool(value)
	case "symbols":
		s.Symbols, err = readList(value)
	default:
		return fmt.Errorf("unknown key %q", key)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

// readString reads one quoted string from the start of v and returns it with
// what follows.
func readString(v string) (string, string, error) {
	if !strings.HasPrefix(v, `"`) {
		return "", "", fmt.Errorf("%q is not a quoted string", v)
	}
	for i := 1; i < len(v); i++ {
		switch v[i] {
		case '\\':
			i++
		case '"':
			s, err := strconv.Unquote(v[:i+1])
			if err != nil {
				return "", "", fmt.Errorf("string %s: %w", v[:i+1], err)
			}
			return s, v[i+1:], nil
		}
	}
	return "", "", fmt.Errorf("string %s is not closed", v)
}

func readWhole(v string) (string, error) {
	s, rest, err := readString(v)
	if err == nil && strings.TrimSpace(rest) != "" {
		err = fmt.Errorf("unexpected %q after the string", rest)
	}
	return s, err
}

func readList(v string) ([]string, error) {
	inner, ok := strings.CutPrefix(v, "[")
	if !ok || !strings.HasSuffix(inner, "]") {
		return nil, errors.New("not a [list] of strings")
	}
	rest := strings.TrimSpace(strings.TrimSuffix(inner, "]"))
	var out []string
	for rest != "" {
		s, after, err := readString(rest)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
		after = strings.TrimSpace(after)
		if after != "" && !strings.HasPrefix(after, ",") {
			return nil, fmt.Errorf("expected a comma before %q", after)
		}
		rest = strings.TrimSpace(strings.TrimPrefix(after, ","))
	}
	return out, nil
}

// stripComment drops a # comment that is not inside a quoted string.
func stripComment(line string) string {
	in := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			if in {
				i++
			}
		case '"':
			in = !in
		case '#':
			if !in {
				return line[:i]
			}
		}
	}
	return line
}
