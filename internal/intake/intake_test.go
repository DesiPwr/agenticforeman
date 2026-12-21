package intake

import (
	"errors"
	"testing"
)

func TestReaderFor(t *testing.T) {
	tests := []struct {
		format string
		err    error
	}{
		{"markdown", nil},
		{"Markdown", nil},
		{"docx", ErrUnsupported},
		{"pdf", ErrUnsupported},
		{"confluence", ErrUnsupported},
		{"rtf", ErrUnknownFormat},
		{"", ErrUnknownFormat},
	}
	for _, tt := range tests {
		r, err := ReaderFor(tt.format)
		if !errors.Is(err, tt.err) || (err == nil) != (r != nil) {
			t.Errorf("ReaderFor(%q) = %v, %v; want error %v", tt.format, r, err, tt.err)
		}
	}
}

func TestFormatOf(t *testing.T) {
	for path, want := range map[string]string{
		"docs/prd.md": "markdown", "PRD.Markdown": "markdown", "a.docx": "docx", "a.pdf": "pdf", "a.txt": "txt", "a": "",
	} {
		if got := FormatOf(path); got != want {
			t.Errorf("FormatOf(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestNameOf(t *testing.T) {
	for path, want := range map[string]string{
		"docs/prd-billing.md": "prd-billing", "/x/PRD Billing v1.3.md": "prd-billing-v1-3", "__Roles__.markdown": "roles",
	} {
		if got := NameOf(path); got != want {
			t.Errorf("NameOf(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestCheckName(t *testing.T) {
	for name, ok := range map[string]bool{"prd-billing": true, "roles2": true, "": false, "PRD": false, "a b": false, "-a": false, "a@b": false} {
		if err := CheckName(name); (err == nil) != ok {
			t.Errorf("CheckName(%q) = %v, want ok %v", name, err, ok)
		}
	}
}

func TestVersionAndClauseID(t *testing.T) {
	if got := Version(" v1.3 "); got != "1.3" {
		t.Errorf("Version = %q", got)
	}
	if got := Version("V2"); got != "2" {
		t.Errorf("Version = %q", got)
	}
	got := ClauseID("prd-billing", "1.3", Clause{Requirement: "4.2.1", Sentence: 2})
	if got != "prd-billing@v1.3#4.2.1.s2" {
		t.Errorf("ClauseID = %q", got)
	}
}
