// Package testcmd is the command QA may run to try one test, written as a
// template such as `go test -run {test} {package}`. A tool pattern can only
// match the command's start, so Check holds the rest of it to the template:
// one test name, one package, no more flags (go test's -o, -exec and
// -coverprofile write files or run programs) and nothing for the shell.
package testcmd

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The placeholders a template holds, each once and as a whole word.
const (
	Test    = "{test}"
	Package = "{package}"
)

var (
	// literal is a template word the shell reads as itself.
	literal = regexp.MustCompile(`^[A-Za-z0-9_./=:,-]+$`)
	// bareTest is a test name the shell reads as itself: no globs, no
	// operators, and a "$" only last, where it expands to nothing.
	bareTest = regexp.MustCompile(`^[A-Za-z0-9_^./-]+\$?$`)
	// pkg is a package path or pattern, such as ./... or a module path.
	pkg = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
	// dollar is a "$" inside double quotes the shell would expand: one
	// followed by anything but "|" or ")". A last "$" stays itself.
	dollar = regexp.MustCompile(`\$[^|)]`)
)

// Template is a parsed test command. The zero value is no command.
type Template struct {
	words []string
}

// Parse reads a template: literal words with {test} and {package} once each,
// as whole words, after at least one literal word.
func Parse(s string) (Template, error) {
	words := strings.Fields(s)
	if len(words) == 0 {
		return Template{}, errors.New("test command is empty")
	}
	for _, p := range []string{Test, Package} {
		if n := count(words, p); n != 1 {
			return Template{}, fmt.Errorf("test command %q must hold %s once as a word, not %d times", s, p, n)
		}
	}
	if words[0] == Test || words[0] == Package {
		return Template{}, fmt.Errorf("test command %q must start with a command, not a placeholder", s)
	}
	for _, w := range words {
		if w != Test && w != Package && !literal.MatchString(w) {
			return Template{}, fmt.Errorf("test command %q: %q is not a plain word", s, w)
		}
	}
	return Template{words: words}, nil
}

func count(words []string, w string) int {
	n := 0
	for _, x := range words {
		if x == w {
			n++
		}
	}
	return n
}

// IsZero reports whether t is no command.
func (t Template) IsZero() bool { return len(t.words) == 0 }

// String is the template as Parse read it, single-spaced.
func (t Template) String() string { return strings.Join(t.words, " ") }

// Prefix is the literal words before the first placeholder, which a tool
// pattern can match.
func (t Template) Prefix() string {
	i := slices.IndexFunc(t.words, func(w string) bool { return w == Test || w == Package })
	return strings.Join(t.words[:i], " ")
}

// Example is the template as a person reads it: go test -run <test> <package>.
func (t Template) Example() string {
	r := strings.NewReplacer(Test, "<test>", Package, "<package>")
	return r.Replace(t.String())
}

// Covers reports whether cmd starts with the template's prefix, which is when
// Check must hold it to the template.
func (t Template) Covers(cmd string) bool {
	prefix := strings.Fields(t.Prefix())
	got := strings.Fields(cmd)
	return len(prefix) > 0 && len(got) >= len(prefix) && slices.Equal(got[:len(prefix)], prefix)
}

// Check returns why cmd is not the template filled in with one test name and
// one package, or nil when it is.
func (t Template) Check(cmd string) error {
	if t.IsZero() {
		return errors.New("no test command is configured")
	}
	got, err := split(cmd)
	if err != nil {
		return err
	}
	if len(got) != len(t.words) {
		return fmt.Errorf("want exactly %s, one test name and one package, and nothing else", t.Example())
	}
	for i, w := range t.words {
		if err := fill(w, got[i]); err != nil {
			return fmt.Errorf("want %s: %w", t.Example(), err)
		}
	}
	return nil
}

// Fill is the template with one test name, in single quotes, and one
// package in it: the command afm itself runs for an agent, which therefore
// gets no say in anything else on the line.
func (t Template) Fill(test, pkg string) (string, error) {
	if t.IsZero() {
		return "", errors.New("no test command is configured")
	}
	if strings.Contains(test, "'") {
		return "", fmt.Errorf("%q is not a test name", test)
	}
	if err := testName(word{text: test, quote: '\''}); err != nil {
		return "", err
	}
	if err := fill(Package, word{text: pkg}); err != nil {
		return "", err
	}
	r := strings.NewReplacer(Test, "'"+test+"'", Package, pkg)
	words := make([]string, len(t.words))
	for i, w := range t.words {
		words[i] = r.Replace(w)
	}
	return strings.Join(words, " "), nil
}

// fill checks one word of the command against the template word w.
func fill(w string, g word) error {
	switch w {
	case Test:
		return testName(g)
	case Package:
		if g.quote != 0 || strings.HasPrefix(g.text, "-") || !pkg.MatchString(g.text) {
			return fmt.Errorf("%q is not a package", g.text)
		}
	default:
		if g.quote != 0 || g.text != w {
			return fmt.Errorf("%q is not %q", g.text, w)
		}
	}
	return nil
}

// testName checks g is one test name the shell passes on as written.
func testName(g word) error {
	switch {
	case strings.HasPrefix(g.text, "-") || g.text == "":
		return fmt.Errorf("%q is not a test name", g.text)
	case g.quote == 0 && !bareTest.MatchString(g.text):
		return fmt.Errorf("quote the test name %q", g.text)
	case g.quote == '"' && (dollar.MatchString(g.text) || strings.ContainsAny(g.text, "`\\")):
		return fmt.Errorf("the shell would expand %q; use single quotes", g.text)
	}
	return nil
}

// word is one shell word: its text, and the quote it was wrapped in, if any.
type word struct {
	text  string
	quote byte
}

// split reads cmd as shell words, each either bare or wholly in one pair of
// quotes. Anything it cannot read that simply is refused.
func split(cmd string) ([]word, error) {
	if strings.ContainsAny(cmd, "\n\r") {
		return nil, errors.New("the command must be one line")
	}
	var words []word
	for rest := strings.TrimLeft(cmd, " \t"); rest != ""; rest = strings.TrimLeft(rest, " \t") {
		w, n, err := next(rest)
		if err != nil {
			return nil, err
		}
		words = append(words, w)
		rest = rest[n:]
	}
	return words, nil
}

// next reads the word s starts with, returning it and how many bytes it took.
func next(s string) (word, int, error) {
	end := strings.IndexAny(s, " \t")
	if end < 0 {
		end = len(s)
	}
	q := s[0]
	if q != '\'' && q != '"' {
		if strings.ContainsAny(s[:end], `'"`) {
			return word{}, 0, fmt.Errorf("a quote inside %q", s[:end])
		}
		return word{text: s[:end]}, end, nil
	}
	closing := strings.IndexByte(s[1:], q)
	if closing < 0 {
		return word{}, 0, fmt.Errorf("unclosed %c quote", q)
	}
	n := closing + 2
	if n < len(s) && s[n] != ' ' && s[n] != '\t' {
		return word{}, 0, errors.New("a quoted word must stand alone")
	}
	return word{text: s[1 : n-1], quote: q}, n, nil
}
