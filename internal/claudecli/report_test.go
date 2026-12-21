package claudecli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseReport(t *testing.T) {
	block := func(body string) string { return "```afm-report\n" + body + "\n```" }
	tests := []struct {
		name string
		text string
		want *Report
	}{
		{name: "report at the end", text: "Done.\n\n" + block(`{"status":"done","summary":"built"}`),
			want: &Report{Status: "done", Summary: "built"}},
		{name: "last report wins", text: block(`{"status":"blocked","summary":"a"}`) + "\nthen\n" + block(`{"status":"done","summary":"b"}`),
			want: &Report{Status: "done", Summary: "b"}},
		{name: "other code blocks ignored", text: "```json\n{\"status\":\"x\"}\n```", want: nil},
		{name: "no report", text: "All finished.", want: nil},
		{name: "malformed JSON", text: block(`{"status":`), want: nil},
		{name: "missing status", text: block(`{"summary":"no status"}`), want: nil},
		{name: "unclosed block", text: "```afm-report\n{\"status\":\"done\"}", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseReport(tt.text)
			switch {
			case got == nil && tt.want == nil:
			case got == nil || tt.want == nil || *got != *tt.want:
				t.Errorf("ParseReport = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestNoCredentialAccess guards the rule that afm never reads, copies or
// forwards credentials: the runner's code must not name a credential store or
// token variable.
func TestNoCredentialAccess(t *testing.T) {
	forbidden := []string{
		".credentials", "credentials.json", "keychain", "find-generic-password",
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "apiKeyHelper",
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		checked++
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		lower := strings.ToLower(string(src))
		for _, s := range forbidden {
			if strings.Contains(lower, strings.ToLower(s)) {
				t.Errorf("%s mentions %q", f, s)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no source files checked")
	}
}
