package intake

import (
	"regexp"
	"strings"
)

// Markdown reads a Markdown document. It works line by line rather than
// through a full Markdown parser: requirements documents use a small part of
// Markdown, and the rules for what starts a requirement are afm's own.
type Markdown struct{}

var (
	fence        = regexp.MustCompile("^(```|~~~)")
	heading      = regexp.MustCompile(`^#{1,6}\s+(.*?)\s*#*\s*$`)
	headingNum   = regexp.MustCompile(`^(\d+(?:\.\d+)*[a-z]?)\.?(?:\s+|$)`)
	lineNum      = regexp.MustCompile(`^(?:\*\*|__)?(\d+(?:\.\d+)+[a-z]?)\.?(?:\*\*|__)?\s+(.*)$`)
	bullet       = regexp.MustCompile(`^(\s*)(?:[-*+]|\d+[.)])\s+(.*)$`)
	lettered     = regexp.MustCompile(`^(\s*)(?:\(([a-z])\)|([a-z])[.)])\s+(.*)$`)
	label        = regexp.MustCompile(`^(?:\*\*|__)?([A-Z][A-Za-z0-9 /-]{0,30}?)(?::(?:\*\*|__)|(?:\*\*|__):|:)\s+(.*)$`)
	versionLine  = regexp.MustCompile(`(?i)^(?:\*\*|__)?version(?:\*\*|__)?\s*:?\s*(?:\*\*|__)?\s*(v?\d[0-9A-Za-z.\-]*)`)
	versionField = regexp.MustCompile(`(?i)^version\s*:\s*["']?(v?\d[0-9A-Za-z.\-]*)`)
	tableRule    = regexp.MustCompile(`^\|?[\s:|-]+\|?$`)
)

// Read splits text into clauses and finds its version.
func (Markdown) Read(text []byte) (Document, error) {
	lines := strings.Split(strings.ReplaceAll(string(text), "\r\n", "\n"), "\n")
	s := &splitter{counts: map[string]int{}}
	lines = s.frontMatter(lines)
	for _, line := range lines {
		s.line(line)
	}
	s.flush()
	return Document{Version: Version(s.version), Clauses: s.clauses, Footnotes: s.footnotes}, nil
}

// splitter is the state of one read: where it is, the paragraph and table
// being gathered, and what it found so far.
type splitter struct {
	version   string
	clauses   []Clause
	footnotes []Clause
	counts    map[string]int // sentences so far per requirement

	inCode bool
	base   string // the requirement being read, empty outside one
	letter string // its lettered item being read, if any
	indent int    // the lettered item's indent

	para    []string
	label   string
	columns []string // the table's header, nil outside a table
}

// frontMatter reads a leading front matter block for its version and
// returns the lines after it.
func (s *splitter) frontMatter(lines []string) []string {
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return lines
	}
	for i := 1; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "---" || t == "..." {
			return lines[i+1:]
		}
		if m := versionField.FindStringSubmatch(t); m != nil && s.version == "" {
			s.version = m[1]
		}
	}
	return lines
}

func (s *splitter) line(line string) {
	t := strings.TrimSpace(line)
	if fence.MatchString(t) {
		s.flush()
		s.inCode = !s.inCode
		return
	}
	if s.inCode {
		return
	}
	if s.version == "" {
		if m := versionLine.FindStringSubmatch(t); m != nil {
			s.flush()
			s.version = m[1]
			return
		}
	}
	switch {
	case t == "":
		s.flush()
	case heading.MatchString(t):
		s.flush()
		s.heading(heading.FindStringSubmatch(t)[1])
	case testReference.MatchString(unlisted(t)):
		// Left out of the paragraph around it, so a wrapped one stays whole.
		s.endTable()
	case strings.HasPrefix(t, "|"):
		s.tableRow(t)
	default:
		s.text(line)
	}
}

// unlisted is a line without the list marker it opens with.
func unlisted(t string) string {
	if m := bullet.FindStringSubmatch(t); m != nil {
		return m[2]
	}
	return t
}

// heading starts the requirement a numbered heading names, or ends the
// one being read.
func (s *splitter) heading(title string) {
	s.base, s.letter = "", ""
	if m := headingNum.FindStringSubmatch(title); m != nil {
		s.base = m[1]
	}
}

// text reads a line of prose: a list item, a lettered item, or a line that
// starts or continues a paragraph.
func (s *splitter) text(line string) {
	s.endTable()
	indent := len(line) - len(strings.TrimLeft(line, " \t"))
	if m := lettered.FindStringSubmatch(line); m != nil && s.base != "" {
		s.flush()
		s.letter, s.indent = m[2]+m[3], len(m[1])
		s.start(m[4])
		return
	}
	if m := bullet.FindStringSubmatch(line); m != nil {
		s.flush()
		s.leaveLetter(len(m[1]))
		s.start(m[2])
		return
	}
	t := strings.TrimSpace(line)
	if len(s.para) == 0 || lineNum.MatchString(t) || label.MatchString(t) || bareLabel.MatchString(t) {
		s.flush()
		s.leaveLetter(indent)
		s.start(t)
		return
	}
	s.para = append(s.para, t)
}

// leaveLetter ends a lettered item when a block at its indent or less,
// which is not part of it, begins.
func (s *splitter) leaveLetter(indent int) {
	if s.letter != "" && indent <= s.indent {
		s.letter = ""
	}
}

// start begins a paragraph, first taking off a requirement number or a
// label it opens with.
func (s *splitter) start(t string) {
	if m := lineNum.FindStringSubmatch(t); m != nil {
		s.base, s.letter = m[1], ""
		t = m[2]
	}
	s.label = ""
	if m := label.FindStringSubmatch(t); m != nil {
		s.label, t = strings.TrimSpace(m[1]), m[2]
	}
	if m := bareLabel.FindStringSubmatch(t); m != nil {
		s.label, t = m[1], ""
	}
	s.para = []string{t}
}

// flush turns the paragraph gathered so far into clauses, one a sentence.
func (s *splitter) flush() {
	s.endTable()
	if len(s.para) == 0 {
		return
	}
	text, lbl := strings.Join(s.para, " "), s.label
	s.para, s.label = nil, ""
	text = strings.TrimSpace(text)
	footnote := Footnote(Clause{Label: lbl, Text: text})
	for _, sentence := range sentences(text) {
		if footnote {
			s.leaveOut(sentence)
			continue
		}
		s.add(lbl, sentence)
	}
}

// leaveOut notes a footnote's sentence, which is no clause.
func (s *splitter) leaveOut(text string) {
	if req := s.requirement(); req != "" {
		s.footnotes = append(s.footnotes, Clause{Requirement: req, Text: text})
	}
}

func (s *splitter) add(lbl, text string) {
	req := s.requirement()
	if req == "" || text == "" {
		return
	}
	if Footnote(Clause{Label: lbl, Text: text}) {
		s.leaveOut(text)
		return
	}
	s.counts[req]++
	s.clauses = append(s.clauses, Clause{Requirement: req, Sentence: s.counts[req], Label: lbl, Text: text})
}

func (s *splitter) requirement() string {
	if s.base == "" || s.letter == "" {
		return s.base
	}
	return s.base + "." + s.letter
}

// tableRow reads a table line: the header, the rule under it, or a body
// row, which is one clause.
func (s *splitter) tableRow(t string) {
	if len(s.para) > 0 {
		s.flush()
	}
	cells := strings.Split(strings.Trim(t, "|"), "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	switch {
	case s.columns == nil:
		s.columns = cells
	case tableRule.MatchString(t):
	default:
		s.add("", row(s.columns, cells))
	}
}

func (s *splitter) endTable() { s.columns = nil }

// row is a body row as `Header: cell; Header: cell`, a cell with no header
// standing alone.
func row(columns, cells []string) string {
	parts := make([]string, 0, len(cells))
	for i, cell := range cells {
		if cell == "" {
			continue
		}
		if i < len(columns) && columns[i] != "" {
			cell = columns[i] + ": " + cell
		}
		parts = append(parts, cell)
	}
	return strings.Join(parts, "; ")
}

// abbreviations end in a full stop without ending a sentence. "No." is
// left out: in requirements it is more often an answer than a number.
var abbreviations = map[string]bool{
	"e.g": true, "i.e": true, "etc": true, "vs": true, "cf": true, "incl": true, "approx": true,
	"mr": true, "mrs": true, "ms": true, "dr": true, "fig": true, "st": true,
}

// sentences splits text after a full stop, question or exclamation mark
// followed by a space, unless the stop ends an abbreviation.
func sentences(text string) []string {
	var out []string
	start := 0
	for i := 0; i < len(text); i++ {
		if !strings.ContainsRune(".!?", rune(text[i])) {
			continue
		}
		end := i + 1
		for end < len(text) && strings.ContainsRune(`"')]*_`, rune(text[end])) {
			end++
		}
		if end >= len(text) || text[end] != ' ' || (text[i] == '.' && abbreviation(text[start:i])) {
			continue
		}
		out = appendSentence(out, text[start:end])
		start, i = end, end
	}
	return appendSentence(out, text[start:])
}

func appendSentence(out []string, s string) []string {
	if s = strings.TrimSpace(s); s != "" {
		out = append(out, s)
	}
	return out
}

// abbreviation says whether the word before a full stop is one.
func abbreviation(before string) bool {
	word := before[strings.LastIndexAny(before, " (")+1:]
	return abbreviations[strings.ToLower(word)]
}
