package codeowners

import (
	"slices"
	"testing"
)

func TestOwnersTakesTheLastMatchingRuleOfEachFile(t *testing.T) {
	text := `# comment
*            @all
*.go         @gophers @org/backend
/docs/       @writers
internal/api/ dev@example.com @api-team
build/**/out @builders
/cmd/*.go    @cmd
web/
`
	rules := Parse(text)
	tests := []struct {
		name  string
		files []string
		want  []string
	}{
		{"fallback", []string{"README.md"}, []string{"@all"}},
		{"extension anywhere", []string{"internal/x/y.go"}, []string{"@gophers", "@org/backend"}},
		{"anchored directory", []string{"docs/a/b.md"}, []string{"@writers"}},
		{"unanchored directory does not match elsewhere", []string{"x/docs/a.md"}, []string{"@all"}},
		{"path with a slash is anchored", []string{"internal/api/h.txt"}, []string{"dev@example.com", "@api-team"}},
		{"double star", []string{"build/a/b/out"}, []string{"@builders"}},
		{"single star stays in its directory", []string{"cmd/afm/main.go"}, []string{"@gophers", "@org/backend"}},
		{"single star", []string{"cmd/main.go"}, []string{"@cmd"}},
		{"a rule with no owners leaves the file unowned", []string{"web/app.js"}, nil},
		{"each owner once across files", []string{"a.go", "b.go", "README"}, []string{"@gophers", "@org/backend", "@all"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rules.Owners(tt.files); !slices.Equal(got, tt.want) {
				t.Errorf("Owners(%v) = %v, want %v", tt.files, got, tt.want)
			}
		})
	}
}

func TestSplitSeparatesUsersTeamsAndEmails(t *testing.T) {
	users, teams := Split([]string{"@ann", "@org/backend", "dev@example.com", "@bob", "@ann"})
	if !slices.Equal(users, []string{"ann", "bob"}) || !slices.Equal(teams, []string{"backend"}) {
		t.Errorf("Split = %v, %v", users, teams)
	}
}
