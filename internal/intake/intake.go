// Package intake splits a requirements document into clauses: each sentence
// of a numbered requirement, so every later step (tickets, coverage, review)
// can name the exact sentence it carries. A format is read by a Reader; only
// Markdown ships, and DOCX, PDF and Confluence plug in behind the same one.
package intake

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Clause is one sentence of a requirement, or one row of a table in it.
// Requirement is its number, such as 4.2.1, or 4.2.1.a for a lettered item
// in it; Sentence counts from 1 within the requirement; Label is the
// labelled line it came from, such as Scope, if any.
type Clause struct {
	Requirement string
	Sentence    int
	Label       string
	Text        string
}

// Document is what a Reader found: the version the document states, empty
// when it states none, and its clauses in document order. Footnotes are the
// sentences left out as footnotes, with no sentence number.
type Document struct {
	Version   string
	Clauses   []Clause
	Footnotes []Clause
}

// Reader reads one format of document.
type Reader interface {
	Read(text []byte) (Document, error)
}

var (
	// ErrUnknownFormat is a format afm does not know.
	ErrUnknownFormat = errors.New("unknown document format")
	// ErrUnsupported is a format afm knows but has no reader for yet.
	ErrUnsupported = errors.New("document format not supported yet")
)

// Formats.
const (
	FormatMarkdown   = "markdown"
	FormatDOCX       = "docx"
	FormatPDF        = "pdf"
	FormatConfluence = "confluence"
)

// ReaderFor is the reader of format, or an error saying why there is none.
func ReaderFor(format string) (Reader, error) {
	switch f := strings.ToLower(strings.TrimSpace(format)); f {
	case FormatMarkdown:
		return Markdown{}, nil
	case FormatDOCX, FormatPDF, FormatConfluence:
		return nil, fmt.Errorf("%s: %w; only markdown is", f, ErrUnsupported)
	}
	return nil, fmt.Errorf("%q: %w; use markdown", format, ErrUnknownFormat)
}

// FormatOf is the format a file's extension names: markdown for .md and
// .markdown, else the extension itself, empty when there is none.
func FormatOf(path string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	if ext == "md" || ext == "markdown" {
		return FormatMarkdown
	}
	return ext
}

var nonName = regexp.MustCompile(`[^a-z0-9]+`)

// NameOf is a document name made from a file name: lower case, with every
// run of other characters made one dash.
func NameOf(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	return strings.Trim(nonName.ReplaceAllString(strings.ToLower(base), "-"), "-")
}

var validName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// CheckName refuses a name a clause id cannot carry plainly.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("document name %q: use lower case letters, digits and single dashes", name)
	}
	return nil
}

// Version is v without spaces or a leading v, so v1.3 and 1.3 are one.
func Version(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 1 && (v[0] == 'v' || v[0] == 'V') {
		return v[1:]
	}
	return v
}

// ClauseID names a clause across documents and versions, such as
// prd-billing@v1.3#4.2.1.s2.
func ClauseID(name, version string, c Clause) string {
	return name + "@v" + Version(version) + "#" + c.Requirement + ".s" + strconv.Itoa(c.Sentence)
}
