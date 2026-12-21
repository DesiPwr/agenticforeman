package naming

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name, title string
		want        Fields
	}{
		{name: "full shape", title: "fix(unlock): keeps the badge",
			want: Fields{Type: "fix", Scope: "unlock", Summary: "keeps the badge"}},
		{name: "no scope", title: "docs: the pilot",
			want: Fields{Type: "docs", Summary: "the pilot"}},
		{name: "spaces around", title: "  feat(api) :  branch names  ",
			want: Fields{Type: "feat", Scope: "api", Summary: "branch names"}},
		{name: "not the shape", title: "Branch names follow the pack's shapes",
			want: Fields{Type: "feat", Summary: "Branch names follow the pack's shapes"}},
		{name: "colon in prose", title: "Kernel: worktree sandbox",
			want: Fields{Type: "feat", Summary: "Kernel: worktree sandbox"}},
		{name: "empty summary", title: "fix(x):",
			want: Fields{Type: "fix", Summary: "fix(x):"}},
		{name: "prose fix", title: "Fix core-services main: flaky tests",
			want: Fields{Type: "fix", Summary: "Fix core-services main: flaky tests"}},
		{name: "prose, fix inside a word", title: "Fixture loader",
			want: Fields{Type: "feat", Summary: "Fixture loader"}},
		{name: "empty", title: "", want: Fields{Type: "feat"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse("XY-3931", tt.title)
			tt.want.Key = "XY-3931"
			tt.want.Slug = Slug(tt.want.Summary)
			if got != tt.want {
				t.Errorf("Parse(%q) = %+v, want %+v", tt.title, got, tt.want)
			}
		})
	}
}

func TestSlug(t *testing.T) {
	tests := []struct{ in, want string }{
		{in: "Kernel: worktree sandbox", want: "kernel-worktree-sandbox"},
		{in: "", want: ""},
		{in: "  Fix  the   PR's \"title\"!! ", want: "fix-the-pr-s-title"},
		{in: "Ünïcode & émoji 🚀 only", want: "n-code-moji-only"},
		{in: strings.Repeat("long ", 30), want: "long-long-long-long-long-long-long-long-long-long"},
		{in: strings.Repeat("a", 60), want: strings.Repeat("a", 50)},
	}
	for _, tt := range tests {
		if got := Slug(tt.in); got != tt.want {
			t.Errorf("Slug(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestEachField(t *testing.T) {
	const title = "fix(unlock): Unlock keeps badge"
	tests := []struct{ tmpl, want string }{
		{tmpl: "{type}", want: "fix"},
		{tmpl: "{scope}", want: "unlock"},
		{tmpl: "{KEY}", want: "XY-3931"},
		{tmpl: "{key}", want: "xy-3931"},
		{tmpl: "{summary}", want: "Unlock keeps badge"},
		{tmpl: "{slug}", want: "unlock-keeps-badge"},
	}
	for _, tt := range tests {
		if got := Render(tt.tmpl, Parse("XY-3931", title)); got != tt.want {
			t.Errorf("Render(%q) = %q, want %q", tt.tmpl, got, tt.want)
		}
	}
}

func TestShapes(t *testing.T) {
	pack := Shapes{Branch: "{type}/{KEY}-{slug}", Title: "{type}({scope}): {KEY} {summary}"}
	tests := []struct {
		name           string
		shapes         Shapes
		key, title     string
		branch, title2 string
	}{
		{name: "pack, in shape", shapes: pack, key: "XY-3931", title: "fix(unlock): Unlock keeps badge",
			branch: "fix/XY-3931-unlock-keeps-badge", title2: "fix(unlock): XY-3931 Unlock keeps badge"},
		{name: "pack, not in shape", shapes: pack, key: "XY-12", title: "Unlock keeps badge",
			branch: "feat/XY-12-unlock-keeps-badge", title2: "feat(xy): XY-12 Unlock keeps badge"},
		{name: "pack, empty title", shapes: pack, key: "XY-12", title: "",
			branch: "feat/XY-12-untitled", title2: "feat(xy): XY-12 untitled"},
		{name: "default", key: "DEV-25", title: "Kernel: worktree sandbox",
			branch: "afm/dev-25-kernel-worktree-sandbox", title2: "Kernel: worktree sandbox (DEV-25)"},
		{name: "default, conventional title", key: "DEV-25", title: "fix(sandbox): keep it",
			branch: "afm/dev-25-fix-sandbox-keep-it", title2: "fix(sandbox): keep it (DEV-25)"},
		{name: "default, empty title", key: "DEV-7", title: "", branch: "afm/dev-7", title2: "untitled (DEV-7)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.shapes.BranchName(tt.key, tt.title); got != tt.branch {
				t.Errorf("BranchName = %q, want %q", got, tt.branch)
			}
			if got := tt.shapes.PRTitle(tt.key, tt.title); got != tt.title2 {
				t.Errorf("PRTitle = %q, want %q", got, tt.title2)
			}
		})
	}
}

func TestCommitShape(t *testing.T) {
	if got := (Shapes{}).CommitShape(); got != "" {
		t.Errorf("no commit template: CommitShape = %q, want empty", got)
	}
	s := Shapes{Commit: "{type}({scope}): {summary} ({KEY})"}
	if got, want := s.CommitShape(), "type(scope): summary (KEY)"; got != want {
		t.Errorf("CommitShape = %q, want %q", got, want)
	}
}

func TestCheck(t *testing.T) {
	tests := []struct {
		tmpl    string
		branch  bool
		wantErr string
	}{
		{tmpl: "{type}/{KEY}-{slug}", branch: true},
		{tmpl: "{type}({scope}): {KEY} {summary}"},
		{tmpl: "{type}/{ticket}", branch: true, wantErr: `unknown field "{ticket}"`},
		{tmpl: "{type}/{slug}", branch: true, wantErr: "{KEY} or {key}"},
		{tmpl: "{type}/{KEY} {summary}", branch: true, wantErr: "{summary}"},
		{tmpl: "  ", wantErr: "blank"},
	}
	for _, tt := range tests {
		err := Check(tt.tmpl, tt.branch)
		switch {
		case tt.wantErr == "" && err != nil:
			t.Errorf("Check(%q) = %v, want nil", tt.tmpl, err)
		case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
			t.Errorf("Check(%q) = %v, want an error naming %q", tt.tmpl, err, tt.wantErr)
		}
	}
}

func TestCommitMatches(t *testing.T) {
	tests := []struct {
		name, tmpl, subject string
		want                bool
	}{
		{name: "no template takes any", subject: "wip", want: true},
		{name: "conventional", tmpl: "{type}({scope}): {summary}", subject: "feat(plan): read CLAUDE.md", want: true},
		{name: "scope may be left out", tmpl: "{type}({scope}): {summary}", subject: "fix: keep the branch", want: true},
		{name: "not a type", tmpl: "{type}({scope}): {summary}", subject: "wip(plan): read it", want: false},
		{name: "no summary", tmpl: "{type}({scope}): {summary}", subject: "feat(plan): ", want: false},
		{name: "prose", tmpl: "{type}({scope}): {summary}", subject: "Read CLAUDE.md", want: false},
		{name: "key at the end", tmpl: "{type}({scope}): {summary} ({KEY})", subject: "feat(plan): read it (DEV-116)", want: true},
		{name: "another ticket's key", tmpl: "{type}({scope}): {summary} ({KEY})", subject: "feat(plan): read it (DEV-117)", want: false},
		{name: "lower key", tmpl: "{key}: {summary}", subject: "dev-116: read it", want: true},
		{name: "upper where lower is asked", tmpl: "{key}: {summary}", subject: "DEV-116: read it", want: false},
		{name: "literal dots are literal", tmpl: "{KEY}. {summary}", subject: "DEV-116x read it", want: false},
		{name: "slug", tmpl: "{type}/{slug}", subject: "fix/read-the-file", want: true},
		{name: "slug has no spaces", tmpl: "{type}/{slug}", subject: "fix/read the file", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Shapes{Commit: tt.tmpl}).CommitMatches("DEV-116", tt.subject); got != tt.want {
				t.Errorf("CommitMatches(%q, %q) = %v, want %v", tt.tmpl, tt.subject, got, tt.want)
			}
		})
	}
}

func TestSquashSubject(t *testing.T) {
	tests := []struct {
		name, tmpl, title, want string
	}{
		{name: "afm's own is GitHub's", title: "feat(ui): ready to merge", want: "feat(ui): ready to merge (DEV-193) (#12)"},
		{name: "the conventions' commit shape", tmpl: "{type}({scope}): {summary} ({KEY})", title: "feat(ui): ready to merge",
			want: "feat(ui): ready to merge (DEV-193)"},
		{name: "prose title takes the default type", tmpl: "{type}: {summary}", title: "Ready to merge", want: "feat: Ready to merge"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Shapes{Commit: tt.tmpl}
			got := s.SquashSubject("DEV-193", tt.title, 12, Change{})
			if got != tt.want {
				t.Errorf("SquashSubject = %q, want %q", got, tt.want)
			}
			if !s.CommitMatches("DEV-193", got) {
				t.Errorf("SquashSubject %q does not match its own shape %q", got, tt.tmpl)
			}
		})
	}
}
