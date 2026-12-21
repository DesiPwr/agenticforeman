package gatecmd

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPattern(t *testing.T) {
	t.Parallel()
	tests := []struct {
		tool, want string
		ok         bool
	}{
		{"Bash(go test *)", "go test *", true},
		{" Bash(git -C * pull --ff-only) ", "git -C * pull --ff-only", true},
		{"Bash()", "", true},
		{"Bash", "", false},
		{"mcp__pg__query", "", false},
		{"Read(src/**)", "", false},
	}
	for _, tt := range tests {
		got, ok := Pattern(tt.tool)
		if got != tt.want || ok != tt.ok {
			t.Errorf("Pattern(%q) = %q, %v; want %q, %v", tt.tool, got, ok, tt.want, tt.ok)
		}
	}
}

// The ticket's own examples pass, and every pattern that could write to the
// repo or its remote is refused with a reason.
func TestCheckPattern(t *testing.T) {
	t.Parallel()
	accepted := []string{
		"go test *", "go vet *", "go build *", "govulncheck *", "git diff *", "git log *",
		"git fetch *", "git -C * pull --ff-only", "gh pr view *", "make test",
	}
	for _, p := range accepted {
		if err := CheckPattern(p); err != nil {
			t.Errorf("CheckPattern(%q) = %v, want accepted", p, err)
		}
	}
	refused := []string{
		"", "*", "* test", "git *", "git commit *", "git push *", "git reset --hard *", "git checkout *",
		"git rebase *", "git merge *", "git tag *", "git rm *", "git -C * push", "git pull *", "rm *", "rm -rf build",
		"go test * > out.txt", "go test *; rm x", "go test * | tee x", "go test $(x)", "go generate *", "go *",
		"gh pr merge *", "gh api *", "gh *", "sh -c *", "xargs *", "cd *", "pushd *", "popd",
		"git fetch --upload-pack=* *", "git fetch \"*\"", "git --work-tree * pull --ff-only", "git -C * --git-dir=* pull", "git -c * diff *", "GIT_DIR=* git log *",
	}
	for _, p := range refused {
		if err := CheckPattern(p); err == nil {
			t.Errorf("CheckPattern(%q) accepted, want refused", p)
		}
	}
}

func TestMatch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		pattern, cmd string
		want         bool
	}{
		{"go test *", "go test -race ./...", true},
		{"go test *", "go test", true},
		{"go test *", "go testify", false},
		{"go test *", "go vet ./...", false},
		{"git -C * pull --ff-only", "git -C ../product pull --ff-only", true},
		{"git -C * pull --ff-only", "git -C ../product pull", false},
		{"make test", "make test", true},
		{"make test", "make test-all", false},
	}
	for _, tt := range tests {
		if got := Match(tt.pattern, tt.cmd); got != tt.want {
			t.Errorf("Match(%q, %q) = %v, want %v", tt.pattern, tt.cmd, got, tt.want)
		}
	}
}

// A command the reviewer runs is refused when an unquoted word holds a
// shell wildcard or a ~ the shell would expand: the shell would turn it into
// paths no check here has seen, such as the worktree under review.
func TestCheckRefusesShellWildcards(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	tests := []struct{ name, cmd string }{
		{"question mark", "git -C ../dev-27? pull --ff-only"},
		{"star", "git -C ../dev-2* pull --ff-only"},
		{"braces", "git -C ../{dev-271} pull --ff-only"},
		{"brackets", "git -C ../dev-27[1] pull --ff-only"},
		{"tilde", "git -C ~/x pull --ff-only"},
		{"tilde after equals", "git -C x pull --ff-only --upload-pack=~/x"},
		{"star in go test", "go test ./internal/*"},
		{"star in a later command", "git status && go test ./internal/*"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Check(tt.cmd, root, root)
			if err == nil || !strings.Contains(err.Error(), "wildcard") {
				t.Errorf("Check(%q) = %v, want it refused as a shell wildcard", tt.cmd, err)
			}
		})
	}
}

// The check reads the command as a shell would: pipelines, lists, quoted
// words, 2>&1 and redirects to /dev/null pass when every command in them
// does, and any other shell form is refused, naming it.
func TestCheckShellForms(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	allowed := []struct{ name, cmd string }{
		{"pipeline", "git log --oneline | head -5"},
		{"and list", "git status && git diff"},
		{"or list", "git diff --quiet || git diff --stat"},
		{"semicolon list", "git status; git log -1"},
		{"newline list", "git status\ngit log -1"},
		{"single quotes", "git log --format='%h %s' -5"},
		{"double quotes", `git log --grep="fix: a b"`},
		{"quoted wildcard", "git log -- '*.go'"},
		{"stderr to stdout", "git fetch origin 2>&1"},
		{"stdout to dev null", "go test ./... > /dev/null"},
		{"stderr to dev null", "git fetch origin 2>/dev/null"},
		{"append to dev null", "go vet ./... >> /dev/null"},
		{"all to dev null", "go vet ./... &> /dev/null"},
		{"stdin from dev null", "go test ./... < /dev/null"},
		{"tilde inside a word", "git diff HEAD~1"},
		{"comment", "git log # comment"},
		{"negated", "! git diff --quiet"},
	}
	for _, tt := range allowed {
		t.Run(tt.name, func(t *testing.T) {
			if err := Check(tt.cmd, root, root); err != nil {
				t.Errorf("Check(%q) = %v, want allowed", tt.cmd, err)
			}
		})
	}
	refused := []struct{ name, cmd, part string }{
		{"command substitution", "echo $(cat secret)", "command substitution"},
		{"backtick substitution", "git -C `pwd` log", "command substitution"},
		{"substitution in double quotes", `git log "$(rm x)"`, "command substitution"},
		{"process substitution in", "cat <(ls)", "process substitution"},
		{"process substitution out", "git log > >(tee x)", "process substitution"},
		{"parameter expansion", "git -C $HOME log", "parameter expansion"},
		{"braced parameter expansion", "git log ${REF}", "parameter expansion"},
		{"expansion in double quotes", `git log "$REF"`, "parameter expansion"},
		{"arithmetic expansion", "git log -$((1+1))", "arithmetic expansion"},
		{"redirect to a file", "go test ./... > out.txt", "redirect"},
		{"append to a file", "go test ./... >> out.txt", "redirect"},
		{"redirect from a file", "go test ./... < in.txt", "redirect"},
		{"stderr to a file", "go test ./... 2> err.txt", "redirect"},
		{"duplicate to a file descriptor", "go test ./... >&3", "redirect"},
		{"here-document", "cat <<EOF\nx\nEOF", "here-document"},
		{"here-string", "cat <<< x", "here-document"},
		{"background job", "go test ./... &", "background"},
		{"subshell", "(git status)", "subshell"},
		{"group", "{ git status; }", "group"},
		{"function", "f() { git status; }", "function"},
		{"if clause", "if git diff --quiet; then git log; fi", "if"},
		{"for loop", "for x in a; do git log; done", "loop"},
		{"environment variable", "GIT_DIR=x git log", "environment variable"},
		{"backslash escape", `git log \*`, "backslash"},
		{"ansi-c quotes", "git log $'x'", "quot"},
		{"unparsable", "git log 'x", "shell"},
		{"write in a pipeline", "git log | tee x", "tee"},
		{"write after a list", "git status && git push", "git push"},
		// A later command would run somewhere other than the directory checked.
		{"cd before a pull", "cd internal && git -C .. pull --ff-only", "cd"},
		{"pushd", "pushd internal; git log", "pushd"},
		{"popd", "popd; git log", "popd"},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			err := Check(tt.cmd, root, root)
			if err == nil || !strings.Contains(err.Error(), tt.part) {
				t.Errorf("Check(%q) = %v, want refused naming %q", tt.cmd, err, tt.part)
			}
		})
	}
}

// packGrants are gate commands of the kind a real pack grants: dozens
// of read-only commands.
var packGrants = []string{
	"git status *", "git fetch *", "git rev-parse *", "git log *", "git diff *", "git show *",
	"git merge-base *", "wc *", "tail *", "head *", "cat *", "ls *", "echo *", "grep *", "go test *", "go vet *",
}

// Every command in a pipeline or list must be granted, and the refusal
// names the one that is not.
func TestGranted(t *testing.T) {
	t.Parallel()
	allowed := []string{
		"git status --porcelain | wc -l && git fetch origin 2>&1 | tail -2; git rev-parse HEAD origin/main; " +
			"git log --oneline origin/main..HEAD | head -20",
		"git log --format='%h %s' -5",
		"git status",
	}
	for _, c := range allowed {
		if err := Granted(c, packGrants); err != nil {
			t.Errorf("Granted(%q) = %v, want allowed", c, err)
		}
	}
	refused := []struct{ cmd, part string }{
		{"git status && git push", "git push"},
		{"git log | sort", "sort"},
		{"make lint", "make lint"},
		{"echo $(cat secret)", "command substitution"},
	}
	for _, tt := range refused {
		err := Granted(tt.cmd, packGrants)
		if err == nil || !strings.Contains(err.Error(), tt.part) {
			t.Errorf("Granted(%q) = %v, want refused naming %q", tt.cmd, err, tt.part)
		}
	}
}

// Examples: a reviewer's first command and a quoted
// git log pass both checks with such grants, and the rest are
// refused by one or the other.
func TestTicketExamples(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	both := func(c string) error {
		if err := Check(c, root, root); err != nil {
			return err
		}
		return Granted(c, packGrants)
	}
	for _, c := range []string{
		"git status --porcelain | wc -l && git fetch origin 2>&1 | tail -2; git rev-parse HEAD origin/main",
		"git log --format='%h %s' -5",
	} {
		if err := both(c); err != nil {
			t.Errorf("%q = %v, want allowed", c, err)
		}
	}
	for _, c := range []string{"git status && git push", "go test ./... > out.txt", "echo $(cat secret)", "cat <(ls)"} {
		if err := both(c); err == nil {
			t.Errorf("%q allowed, want refused", c)
		}
	}
}

// A command that fits a granted pattern is still refused when it writes:
// the pattern's wildcard could hide a push or a redirect.
func TestCheck(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	other := t.TempDir()
	allowed := []string{
		"go test -race ./...", "go vet ./...", "go build ./...", "git diff origin/main...HEAD",
		"git fetch origin main", "git fetch 'origin' main", "git -C " + other + " pull --ff-only", "gh pr view 12 --json body",
		"git -C " + root + " -C " + other + " pull --ff-only", "git -C " + filepath.Dir(other) + " -C " + filepath.Base(other) + " pull --ff-only",
	}
	for _, c := range allowed {
		if err := Check(c, root, root); err != nil {
			t.Errorf("Check(%q) = %v, want allowed", c, err)
		}
	}
	refused := []string{
		"go test ./... > out.txt", "go test ./... && git push", "go test -o x ./...", "go test -coverprofile=c.out ./...",
		"go build -o bin/afm ./cmd/afm", "go vet -vettool=x ./...", "git -C x push --force pull --ff-only",
		"git -C " + root + " pull --ff-only", "git -C " + filepath.Join(root, "sub") + " pull --ff-only", "git -C . pull --ff-only",
		"git pull --ff-only", "git diff --output=x", "gh pr merge 12", "rm -rf x", "go test $(rm x)",
		// git options that point it at the worktree under review whatever -C says.
		"git -C " + other + " --work-tree " + root + " pull --ff-only",
		"git -C " + other + " --work-tree=" + root + " pull --ff-only",
		"git -C " + other + " --git-dir=" + filepath.Join(root, ".git") + " pull --ff-only",
		"git -C " + other + " --git-dir " + filepath.Join(root, ".git") + " pull --ff-only",
		"git -C " + other + " -c core.worktree=" + root + " pull --ff-only",
		"git -C " + other + " pull --ff-only --work-tree=" + root,
		"GIT_WORK_TREE=" + root + " git -C " + other + " pull --ff-only",
		"GIT_DIR=x go test ./...",
		// git resolves each relative -C against the one before it.
		"git -C " + filepath.Join(root, "internal") + " -C .. pull --ff-only",
		"git -C " + other + " -C " + root + " pull --ff-only",
		// git runs these programs, through the shell for a local remote.
		`git fetch "--upload-pack=git push -f origin HEAD:main #" .`,
		"git fetch --upload-pack=x .",
		"git fetch --upload-pack x .",
		"git -C " + other + " pull --ff-only --upload-pack=x",
		"git fetch --receive-pack=x origin",
		"git fetch --exec=x origin",
		"git fetch ext::x",
		// A quoted word reaches git or go unquoted, past the option checks.
		"git -C " + other + ` "--work-tree=` + root + `" pull --ff-only`,
		"git -C " + other + " '--git-dir=" + filepath.Join(root, ".git") + "' pull --ff-only",
		`go test "-o" x ./...`,
		"go test ./... '-coverprofile=c.out'",
	}
	for _, c := range refused {
		err := Check(c, root, root)
		if err == nil {
			t.Errorf("Check(%q) allowed, want refused", c)
			continue
		}
		if strings.TrimSpace(err.Error()) == "" {
			t.Errorf("Check(%q) refused with no reason", c)
		}
	}
}

// A pipe leads only into a read-only text command, and sort may not write
// its output to a file or run a program.
func TestCheckPipes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, c := range []string{
		"git log | head -5", "git status --porcelain | wc -l", "git log | grep fix | sort -r | tail -2",
		"git fetch origin 2>&1 | tail -2", "sort -k1,1 -r x", "git log | sort --reverse", "sort --check x", "sort --numeric-sort x",
	} {
		if err := Check(c, root, root); err != nil {
			t.Errorf("Check(%q) = %v, want allowed", c, err)
		}
	}
	refused := []struct{ cmd, part string }{
		{"git diff --stat | git fetch origin", "pipe"},
		{"git log | cat", "pipe"},
		{"git log | head | git status", "pipe"},
		{"git log | sort -o x", "sort -o"},
		{"sort -ro x y", "sort -ro"},
		{"sort --output=x y", "sort --output"},
		{"sort --compress-program=x y", "sort --compress-program"},
		// sort takes any unambiguous start of a long option.
		{"git log | sort --out=/tmp/f", "sort --out"},
		{"git log | sort --o /tmp/f", "sort --o"},
		{"sort --outp=x y", "sort --outp"},
		{"sort --compress-prog=sh x", "sort --compress-prog"},
		{"sort --co sh x", "sort --co"},
	}
	for _, tt := range refused {
		err := Check(tt.cmd, root, root)
		if err == nil || !strings.Contains(err.Error(), tt.part) {
			t.Errorf("Check(%q) = %v, want refused naming %q", tt.cmd, err, tt.part)
		}
	}
}

// A repo with more than one Go module runs go in the one below the root
// with go -C: the read-only go commands pass with it, the rest are refused
// as without it, and a -C directory outside the worktree is refused.
func TestGoDirectory(t *testing.T) {
	t.Parallel()
	accepted := []string{"go -C * vet *", "go -C * test *", "go -C * build *", "go -C * list *", "go -C tests/integration vet *"}
	for _, p := range accepted {
		if err := CheckPattern(p); err != nil {
			t.Errorf("CheckPattern(%q) = %v, want accepted", p, err)
		}
	}
	refused := []struct{ pattern, part string }{
		{"go -C * generate *", "go generate changes files"},
		{"go -C * get *", "go get changes files"},
		{"go -C * *", "wildcard"},
		{"go -C * build -o x *", "go build -o writes a file"},
		{"go -C * test -coverprofile=c.out *", "writes a file"},
		{"go -C /etc vet *", "outside the worktree"},
		{"go -C ../other vet *", "outside the worktree"},
		{"go -C", "names no go command"},
		{"go -C * -C * vet *", "-C"},
		{"go -n vet *", "before go's command"},
	}
	for _, tt := range refused {
		err := CheckPattern(tt.pattern)
		if err == nil || !strings.Contains(err.Error(), tt.part) {
			t.Errorf("CheckPattern(%q) = %v, want refused naming %q", tt.pattern, err, tt.part)
		}
	}
	root := t.TempDir()
	other := t.TempDir()
	sub := filepath.Join(root, "tests", "integration")
	ok := []string{
		"go -C tests/integration vet -tags=integration ./gateway/ratelimit/",
		"go -C " + sub + " test ./...", "go -C=tests/integration list ./...", "go -C . build ./...",
	}
	for _, c := range ok {
		if err := Check(c, root, root); err != nil {
			t.Errorf("Check(%q) = %v, want allowed", c, err)
		}
	}
	if err := Check("go -C .. vet ./...", sub, root); err != nil {
		t.Errorf("Check(go -C .. vet) from a subfolder = %v, want allowed", err)
	}
	bad := []struct{ cmd, part string }{
		{"go -C " + other + " vet ./...", "outside the worktree"},
		{"go -C .. vet ./...", "outside the worktree"},
		{"go -C=" + other + " test ./...", "outside the worktree"},
		{"go -C tests/integration generate ./...", "go generate changes files"},
		{"go -C tests/integration build -o x ./...", "writes a file"},
	}
	for _, tt := range bad {
		err := Check(tt.cmd, root, root)
		if err == nil || !strings.Contains(err.Error(), tt.part) {
			t.Errorf("Check(%q) = %v, want refused naming %q", tt.cmd, err, tt.part)
		}
	}
}

// git rev-parse --git-dir and its kin only print a path, so a gate granted
// git rev-parse may run them, alone or with -C. Before git's command and
// after any other command, --git-dir and --work-tree are refused as before.
func TestRevParseQueries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	other := t.TempDir()
	grants := []string{"git rev-parse *", "git -C * rev-parse *"}
	for _, p := range grants {
		if err := CheckPattern(p); err != nil {
			t.Errorf("CheckPattern(%q) = %v, want accepted", p, err)
		}
	}
	var allowed []string
	for _, q := range []string{"--git-dir", "--absolute-git-dir", "--show-toplevel", "--git-dir --show-toplevel"} {
		allowed = append(allowed, "git rev-parse "+q, "git -C "+other+" rev-parse "+q,
			"git -C "+root+" rev-parse "+q, "git -C internal rev-parse "+q)
	}
	for _, c := range allowed {
		if err := Granted(c, grants); err != nil {
			t.Errorf("Granted(%q) = %v, want granted", c, err)
		}
		if err := Check(c, root, root); err != nil {
			t.Errorf("Check(%q) = %v, want allowed", c, err)
		}
	}
	refused := []struct{ cmd, part string }{
		{"git --git-dir=x log", "git --git-dir=x is refused: before git's command only -C, -P and --no-pager may be given"},
		{"git --work-tree=x status", "git --work-tree=x is refused: before git's command only -C, -P and --no-pager may be given"},
		{"git -c core.worktree=x status", "git -c is refused: before git's command only -C, -P and --no-pager may be given"},
		{"git log --git-dir=x", "git log --git-dir=x points git at another worktree or repo, which may be the one under review"},
		{"git status --work-tree=x", "git status --work-tree=x points git at another worktree or repo"},
		{"git -C " + other + " diff --git-dir", "git diff --git-dir points git at another worktree or repo"},
		{"git -C " + other + " pull --ff-only --work-tree", "git pull --work-tree points git at another worktree or repo"},
		{"git rev-parse --git-dir=x", "git rev-parse --git-dir=x points git at another worktree or repo"},
		{"git --git-dir=x rev-parse --git-dir", "before git's command only -C, -P and --no-pager may be given"},
	}
	for _, tt := range refused {
		err := Check(tt.cmd, root, root)
		if err == nil || !strings.Contains(err.Error(), tt.part) {
			t.Errorf("Check(%q) = %v, want refused naming %q", tt.cmd, err, tt.part)
		}
	}
}
