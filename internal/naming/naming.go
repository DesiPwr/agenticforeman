// Package naming assembles a ticket's branch name, pull request title and
// commit subject shape from a pack's templates, so they pass a repo's own
// naming checks (docs/design.md, Quality gates). With no templates, afm's
// own shapes are kept.
package naming

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// MaxSlug caps a slug's length, in bytes of lower case ASCII.
const MaxSlug = 50

// DefaultType is the type of a ticket whose title is not "type(scope): summary".
const DefaultType = "feat"

// Shapes are a pack's [git] templates; an empty one keeps afm's shape.
type Shapes struct {
	Branch string
	Title  string // the pull request's
	Commit string
}

// Fields are what a template may use, read from a ticket's key and title.
type Fields struct {
	Type    string
	Scope   string
	Key     string // as the tracker writes it
	Summary string
	Slug    string
}

// fieldNames are the placeholders a template may hold.
var fieldNames = []string{"{type}", "{scope}", "{KEY}", "{key}", "{summary}", "{slug}"}

// conventional matches a title written "type(scope): summary". Only the
// conventional commit types count, so a title such as "Kernel: sandbox" is
// prose, not a type.
var conventional = regexp.MustCompile(`^(feat|fix|docs|refactor|test|ci|chore|perf|build|style|revert)(?:\(([^)]*)\))?\s*:\s*(\S.*)$`)

var placeholder = regexp.MustCompile(`\{[^{}]*\}`)

// fixTitle matches a title in prose that says it fixes something.
var fixTitle = regexp.MustCompile(`(?i)^fix(es|ed)?\b`)

// Parse reads the fields from a ticket's key and title. A title not in the
// shape is all summary with no scope, of type fix when it starts "Fix",
// else feat.
func Parse(key, title string) Fields {
	title = strings.TrimSpace(title)
	f := Fields{Type: DefaultType, Key: key, Summary: title}
	if m := conventional.FindStringSubmatch(title); m != nil {
		f.Type, f.Scope, f.Summary = m[1], strings.TrimSpace(m[2]), strings.TrimSpace(m[3])
	} else if fixTitle.MatchString(title) {
		f.Type = "fix"
	}
	f.Slug = Slug(f.Summary)
	return f
}

// Render fills tmpl with f. With no scope, the template's "({scope})" goes
// too, so "{type}({scope}): x" reads "feat: x".
func Render(tmpl string, f Fields) string {
	if f.Scope == "" {
		tmpl = strings.ReplaceAll(tmpl, "({scope})", "")
	}
	return strings.NewReplacer(
		"{type}", f.Type, "{scope}", f.Scope, "{KEY}", f.Key, "{key}", strings.ToLower(f.Key),
		"{summary}", f.Summary, "{slug}", f.Slug,
	).Replace(tmpl)
}

// BranchName is the ticket's branch. afm's own is "afm/<key>-<title slug>",
// lower case. Every field of the pack's shape is filled; a name that still
// does not match the shape is built again from fields made to fit it.
func (s Shapes) BranchName(key, title string) string {
	if s.Branch == "" {
		name := "afm/" + strings.ToLower(key)
		if slug := Slug(title); slug != "" {
			name += "-" + slug
		}
		return name
	}
	f := Parse(key, title).Filled()
	if name := Render(s.Branch, f); s.BranchMatches(key, name) {
		return name
	}
	return Render(s.Branch, f.rebuilt())
}

// PRTitle is the ticket's pull request title before it is built, as a plan
// shows it: PRTitleFor with no change.
func (s Shapes) PRTitle(key, title string) string {
	t, _ := s.PRTitleFor(key, title, Change{})
	return t
}

// PRTitleFor is the ticket's pull request title, its type and scope read
// from the change its branch made. afm's own is "<title> (<KEY>)". Every
// field of the pack's shape is filled; a title that does not match the shape
// is refused and built again from fields made to fit it, and one that still
// does not is returned with an error.
func (s Shapes) PRTitleFor(key, title string, ch Change) (string, error) {
	if s.Title == "" {
		return fmt.Sprintf("%s (%s)", cmp.Or(strings.Join(strings.Fields(title), " "), Untitled), key), nil
	}
	f := Parse(key, title).From(ch).Filled()
	if t := Render(s.Title, f); s.TitleMatches(key, t) {
		return t, nil
	}
	t := Render(s.Title, f.rebuilt())
	if !s.TitleMatches(key, t) {
		return t, fmt.Errorf("pull request title %q does not match its shape %q", t, s.Title)
	}
	return t, nil
}

// TitleMatches reports whether title is in the pull request title's shape
// for the ticket key, every field filled and no space doubled.
func (s Shapes) TitleMatches(key, title string) bool {
	if strings.Contains(title, "  ") {
		return false
	}
	if s.Title == "" {
		return regexp.MustCompile(`^\S(?:.*\S)? \(` + regexp.QuoteMeta(key) + `\)$`).MatchString(title)
	}
	return shapePattern(s.Title, strictFields(key)).MatchString(title)
}

// BranchMatches reports whether branch is in the branch's shape for the
// ticket key, every field filled.
func (s Shapes) BranchMatches(key, branch string) bool {
	if s.Branch == "" {
		return regexp.MustCompile(`^afm/` + regexp.QuoteMeta(strings.ToLower(key)) + `(?:-` + slugPattern + `)?$`).MatchString(branch)
	}
	return shapePattern(s.Branch, strictFields(key)).MatchString(branch)
}

// SquashSubject is the subject of the commit a squash merge of the ticket's
// pull request pr makes: the commit template filled in, so the commit on the
// base follows the conventions its builder did, or, with none, GitHub's own
// "<pull request title> (#pr)". Its type and scope are read from ch, the
// change the pull request makes, as its title's are.
func (s Shapes) SquashSubject(key, title string, pr int, ch Change) string {
	if s.Commit == "" {
		t, _ := s.PRTitleFor(key, title, ch)
		return fmt.Sprintf("%s (#%d)", t, pr)
	}
	return strings.TrimSpace(Render(s.Commit, Parse(key, title).From(ch).Filled()))
}

// CommitSubject is the subject afm commits a ticket's work under, such as
// a worker's builder's edits: the commit template filled, its
// type and scope read from ch as a pull request title's are, and built
// again from fields made to fit it when it does not match. The template
// must be set.
func (s Shapes) CommitSubject(key, title string, ch Change) string {
	f := Parse(key, title).From(ch).Filled()
	if sub := strings.TrimSpace(Render(s.Commit, f)); s.CommitMatches(key, sub) {
		return sub
	}
	return strings.TrimSpace(Render(s.Commit, f.rebuilt()))
}

// CommitShape is the commit subject shape told to a builder, with each field
// named, such as "type(scope): summary (KEY)"; empty when the pack sets none.
func (s Shapes) CommitShape() string {
	return placeholder.ReplaceAllStringFunc(s.Commit, func(p string) string { return strings.Trim(p, "{}") })
}

// CommitMatches reports whether subject is in the commit template's shape
// for the ticket key. With no template every subject is.
func (s Shapes) CommitMatches(key, subject string) bool {
	if s.Commit == "" {
		return true
	}
	return commitPattern(s.Commit, key).MatchString(subject)
}

// fieldPatterns are what each field matches in a subject. "({scope})" is
// optional as a whole, as Render leaves it out when there is no scope.
func fieldPatterns(key string) map[string]string {
	return map[string]string{
		"({scope})": `(?:\([^()]+\))?`,
		"{type}":    typePattern,
		"{scope}":   `[^()]+`,
		"{KEY}":     regexp.QuoteMeta(key),
		"{key}":     regexp.QuoteMeta(strings.ToLower(key)),
		"{summary}": `\S.*`,
		"{slug}":    slugPattern,
	}
}

const (
	typePattern = `(?:feat|fix|docs|refactor|test|ci|chore|perf|build|style|revert)`
	slugPattern = `[a-z0-9]+(?:-[a-z0-9]+)*`
)

// strictFields are what each field matches in a name afm makes: every one
// filled, a scope with no spaces or brackets, a summary with no space at
// either end.
func strictFields(key string) map[string]string {
	f := fieldPatterns(key)
	f["({scope})"] = `\(` + scopePattern + `\)`
	f["{scope}"] = scopePattern
	f["{summary}"] = `\S(?:.*\S)?`
	return f
}

var commitField = regexp.MustCompile(`\(\{scope\}\)|\{[^{}]*\}`)

// commitPattern is tmpl as a whole-subject pattern: its fields as
// fieldPatterns say.
func commitPattern(tmpl, key string) *regexp.Regexp {
	return shapePattern(tmpl, fieldPatterns(key))
}

// shapePattern is tmpl as a whole-name pattern: its fields as fields say,
// the rest literal.
func shapePattern(tmpl string, fields map[string]string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	last := 0
	for _, m := range commitField.FindAllStringIndex(tmpl, -1) {
		b.WriteString(regexp.QuoteMeta(tmpl[last:m[0]]))
		p, ok := fields[tmpl[m[0]:m[1]]]
		if !ok {
			p = regexp.QuoteMeta(tmpl[m[0]:m[1]])
		}
		b.WriteString(p)
		last = m[1]
	}
	b.WriteString(regexp.QuoteMeta(tmpl[last:]) + "$")
	return regexp.MustCompile(b.String())
}

// Check refuses a template a ticket could not be named by: one with an
// unknown field, or, for a branch, one that would not name each ticket's
// branch apart or would put spaces in it.
func Check(tmpl string, branch bool) error {
	if strings.TrimSpace(tmpl) == "" {
		return errors.New("is blank; leave it out to keep afm's shape")
	}
	for _, p := range placeholder.FindAllString(tmpl, -1) {
		if !slices.Contains(fieldNames, p) {
			return fmt.Errorf("has unknown field %q; it may use %s", p, strings.Join(fieldNames, ", "))
		}
	}
	if !branch {
		return nil
	}
	if !strings.Contains(tmpl, "{KEY}") && !strings.Contains(tmpl, "{key}") {
		return errors.New("needs {KEY} or {key}, so each ticket has its own branch")
	}
	if strings.Contains(tmpl, "{summary}") {
		return errors.New("cannot use {summary}, which holds spaces; use {slug}")
	}
	return nil
}

// Slug is s in lower case ASCII, words joined by "-", at most MaxSlug
// bytes, cut at a word boundary.
func Slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) <= MaxSlug {
		return slug
	}
	cut := slug[:MaxSlug]
	if slug[MaxSlug] != '-' {
		if i := strings.LastIndex(cut, "-"); i > 0 {
			cut = cut[:i]
		}
	}
	return strings.Trim(cut, "-")
}
