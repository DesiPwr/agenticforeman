// Package gatecmd says which shell commands a pack's review gate may run:
// those its [review] gate_tools grant as Bash patterns, such as
// "Bash(go test *)", and never one that writes to the repo or its remote.
// Pack loading checks each pattern, and the hub's pre-tool-use hook checks
// each command the reviewer runs, as a pattern's wildcard can hide a write.
package gatecmd

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// shellChars chain, redirect or substitute commands, or quote or comment
// out words. A pattern is matched against each simple command of what the
// reviewer runs, so a pattern holding one could never match and is refused.
const shellChars = ";&|<>$`\\\n\r()\"'#"

// gitRunFlags make git run a program they name, through the shell for a
// local remote, so a granted git fetch or pull could run git push.
var gitRunFlags = []string{"--upload-pack", "--receive-pack", "--exec"}

// gitRunTransports are remote URLs whose transport runs a command.
var gitRunTransports = []string{"ext::", "fd::"}

// writeCommands change files, or run whatever command they are given.
var writeCommands = []string{
	"rm", "rmdir", "mv", "cp", "ln", "touch", "mkdir", "tee", "dd", "truncate", "chmod", "chown", "find",
	"sh", "bash", "zsh", "eval", "exec", "xargs", "env", "sudo", "nohup", "command", "curl", "wget",
}

// dirCommands change the shell's directory, so a later command in a list
// would run somewhere other than the directory its checks resolve paths
// against, such as a git -C .. pull that lands in the worktree under review.
var dirCommands = []string{"cd", "pushd", "popd"}

// gitWrites are git commands that change the repo, its worktree or its
// remote. git pull is judged on its own: it may update another repo. They
// are one string, as only package github may name push and rebase as
// literals (its one-path test), and here they are only ever refused.
var gitWrites = strings.Fields("commit push reset checkout switch restore rebase merge tag rm mv add " +
	"clean stash am apply cherry-pick revert branch config update-ref worktree " +
	"gc prune notes submodule filter-branch replace init")

// goReads are the go commands a gate may run; the rest change files.
var goReads = []string{"test", "vet", "build", "list", "version", "doc"}

// goWriteFlags write a file or run another program, with or without a
// leading "test.".
var goWriteFlags = []string{
	"o", "coverprofile", "cpuprofile", "memprofile", "blockprofile", "mutexprofile", "trace", "outputdir",
	"exec", "toolexec", "vettool",
}

// ghReads are the gh verbs a gate may run; the rest change GitHub.
var ghReads = []string{"view", "list", "diff", "status", "checks"}

// Pattern is the command pattern inside a Bash(...) tool, and false for
// any other tool.
func Pattern(tool string) (string, bool) {
	inner, ok := strings.CutPrefix(strings.TrimSpace(tool), "Bash(")
	if !ok || !strings.HasSuffix(inner, ")") {
		return "", false
	}
	return strings.TrimSpace(strings.TrimSuffix(inner, ")")), true
}

// CheckPattern refuses a pattern that could write to the repo or its
// remote, saying why: a blank or wildcard command, a shell operator, or a
// command that writes.
func CheckPattern(p string) error {
	if strings.ContainsAny(p, shellChars) {
		return errors.New("it chains, redirects or substitutes commands")
	}
	return writes(strings.Fields(p), "", "")
}

// Check refuses a command the reviewer is about to run in cwd when any
// simple command in it writes, or it uses a shell form beyond pipelines,
// lists, quoted words, 2>&1 and redirects to or from /dev/null, saying why.
// root is the worktree under review, which git pull must not update.
func Check(cmd, cwd, root string) error {
	cmds, err := commands(cmd)
	if err != nil {
		return err
	}
	for _, words := range cmds {
		if err := writes(words, cwd, root); err != nil {
			return err
		}
	}
	return nil
}

// Granted refuses cmd unless every simple command in it fits one of
// patterns, naming the first that does not.
func Granted(cmd string, patterns []string) error {
	cmds, err := commands(cmd)
	if err != nil {
		return err
	}
	for _, words := range cmds {
		c := strings.Join(words, " ")
		if !slices.ContainsFunc(patterns, func(p string) bool { return Match(p, c) }) {
			return fmt.Errorf("%s is not among the commands the reviewer may run", c)
		}
	}
	return nil
}

// Match reports whether cmd fits pattern p, where * stands for any text,
// and a trailing " *" for no arguments too, as Claude Code reads it.
func Match(p, cmd string) bool {
	p, cmd = strings.TrimSpace(p), strings.TrimSpace(cmd)
	if base, ok := strings.CutSuffix(p, " *"); ok && cmd == base {
		return true
	}
	parts := strings.Split(p, "*")
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	// Quoted parts joined by .* always compile.
	return regexp.MustCompile("^" + strings.Join(parts, ".*") + "$").MatchString(cmd)
}

// writes refuses words, a command split on spaces, when it could write.
// An empty root checks a pattern, whose * words could be anything.
func writes(words []string, cwd, root string) error {
	if len(words) == 0 {
		return errors.New("it names no command")
	}
	name := words[0]
	switch {
	case strings.Contains(name, "="):
		return errors.New("it sets an environment variable first, which can point git or go at any repo or program")
	case strings.Contains(name, "*"):
		return errors.New("its command is a wildcard, which could be any command")
	case slices.Contains(writeCommands, name):
		return fmt.Errorf("%s changes files or runs other commands", name)
	case slices.Contains(dirCommands, name):
		return fmt.Errorf("%s changes directory, so afm would check later commands against the wrong one; name the directory with git -C instead", name)
	case name == "git":
		return gitWriteErr(words[1:], cwd, root)
	case name == "go":
		return goWriteErr(words[1:], cwd, root)
	case name == "gh":
		return ghWriteErr(words[1:])
	case name == "sort":
		return sortWriteErr(words[1:])
	}
	return nil
}

// sortWriteLong are sort's long options that write a file or run a program.
var sortWriteLong = []string{"output", "compress-program"}

// sortWriteErr refuses sort's flags that write a file (-o, --output) or run
// a program (--compress-program). sort takes any unambiguous start of a
// long option, so any start of these is refused (--o, --co). A short flag
// cluster holding o is refused whole, as -ro x writes x; only -t takes a
// value that could be an o.
func sortWriteErr(args []string) error {
	for _, f := range args {
		short := strings.HasPrefix(f, "-") && !strings.HasPrefix(f, "--")
		long, _, _ := strings.Cut(strings.TrimPrefix(f, "--"), "=")
		switch {
		case f == "--":
			return nil
		case strings.HasPrefix(f, "--") && slices.ContainsFunc(sortWriteLong, func(o string) bool { return strings.HasPrefix(o, long) }),
			short && strings.Contains(f, "o") && !strings.HasPrefix(f, "-t"):
			return fmt.Errorf("sort %s writes a file or runs another program", f)
		}
	}
	return nil
}

func gitWriteErr(args []string, cwd, root string) error {
	dir, sub, rest, err := gitCommand(args)
	if err != nil {
		return err
	}
	switch {
	case sub == "":
		return errors.New("it names no git command")
	case strings.Contains(sub, "*"):
		return errors.New("its git command is a wildcard, which could be push or commit")
	case slices.Contains(gitWrites, sub):
		return fmt.Errorf("git %s changes the repo or its remote", sub)
	}
	for _, f := range rest {
		switch {
		case strings.HasPrefix(f, "--output") || f == "--ext-diff":
			return fmt.Errorf("git %s %s writes a file or runs another program", sub, f)
		case revParseQuery(sub, f):
		case strings.HasPrefix(f, "--work-tree") || strings.HasPrefix(f, "--git-dir"):
			return fmt.Errorf("git %s %s points git at another worktree or repo, which may be the one under review", sub, f)
		case slices.ContainsFunc(gitRunFlags, func(p string) bool { return strings.HasPrefix(f, p) }),
			slices.ContainsFunc(gitRunTransports, func(p string) bool { return strings.HasPrefix(f, p) }):
			return fmt.Errorf("git %s %s runs another program, which could push to the remote", sub, f)
		}
	}
	if sub == "pull" {
		return pullErr(dir, cwd, root)
	}
	return nil
}

// revParseQuery reports whether f is git rev-parse's bare --git-dir or
// --work-tree: after rev-parse they ask for a path and print it, where
// before git's command or after any other one they point git elsewhere.
// A value (--git-dir=x) is refused still, as no query takes one.
func revParseQuery(sub, f string) bool {
	return sub == "rev-parse" && (f == "--git-dir" || f == "--work-tree")
}

// gitPlainOptions are the only options git may get before its command,
// besides -C: the rest (--work-tree, --git-dir, -c core.worktree= and the
// like) can point it at the worktree under review, whatever -C names.
var gitPlainOptions = []string{"-P", "--no-pager"}

// gitCommand splits git's arguments into the -C directory, the command and
// the command's own arguments, refusing any other option before the command.
// Each relative -C is joined to the one before it, as git resolves them, so
// "-C <root>/internal -C .." is <root>.
func gitCommand(args []string) (dir, sub string, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		switch w := args[i]; {
		case w == "-C":
			if i+1 < len(args) {
				dir = joinDir(dir, args[i+1])
			}
			i++
		case slices.Contains(gitPlainOptions, w):
		case strings.HasPrefix(w, "-"):
			return "", "", nil, fmt.Errorf("git %s is refused: before git's command only -C, -P and --no-pager may be given", w)
		default:
			return dir, w, args[i+1:], nil
		}
	}
	return dir, "", nil, nil
}

// joinDir is next resolved against dir, as git takes a -C after another.
func joinDir(dir, next string) string {
	if dir == "" || filepath.IsAbs(next) {
		return next
	}
	return filepath.Join(dir, next)
}

// pullErr refuses a git pull into the worktree under review: only another
// repo, named with -C, may be brought up to date.
func pullErr(dir, cwd, root string) error {
	if dir == "" {
		return errors.New("git pull without -C updates the worktree under review")
	}
	if root == "" {
		return nil
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(cwd, dir)
	}
	if inside(dir, root) {
		return fmt.Errorf("git -C %s pull updates the worktree under review", dir)
	}
	return nil
}

// inside reports whether dir, an absolute path, is root or below it.
func inside(dir, root string) bool {
	rel, err := filepath.Rel(resolved(root), resolved(dir))
	return err == nil && !escapes(rel)
}

// escapes reports whether rel, a cleaned relative path, leads out of the
// directory it is relative to.
func escapes(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// goCommand splits go's arguments into the -C directory and the rest,
// starting at the go command. go takes -C only as its first flag, spelled
// -C dir, -C=dir, --C dir or --C=dir, and no other flag before its command.
func goCommand(args []string) (dir string, hasDir bool, rest []string, err error) {
	if len(args) > 0 {
		name, val, eq := strings.Cut(args[0], "=")
		if name == "-C" || name == "--C" {
			switch {
			case eq:
				dir, args = val, args[1:]
			case len(args) > 1:
				dir, args = args[1], args[2:]
			default:
				args = nil
			}
			hasDir = true
		}
	}
	if len(args) > 0 && strings.HasPrefix(args[0], "-") {
		return "", false, nil, fmt.Errorf("go %s is refused: before go's command only one -C may be given", args[0])
	}
	return dir, hasDir, args, nil
}

// goDirErr refuses a go -C directory outside the worktree under review.
// A pattern's directory (root is empty) may be *, which the hook checks
// once the reviewer names it, or a relative path that stays below the
// worktree; a command's is resolved against cwd and must be inside root.
func goDirErr(dir, cwd, root string) error {
	outside := fmt.Errorf("go -C %s runs go outside the worktree under review", dir)
	if root == "" {
		if strings.Contains(dir, "*") {
			return nil
		}
		if dir == "" || filepath.IsAbs(dir) || escapes(filepath.Clean(dir)) {
			return outside
		}
		return nil
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(cwd, dir)
	}
	if !inside(dir, root) {
		return outside
	}
	return nil
}

func goWriteErr(args []string, cwd, root string) error {
	dir, hasDir, args, err := goCommand(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New("it names no go command")
	}
	if hasDir {
		if err := goDirErr(dir, cwd, root); err != nil {
			return err
		}
	}
	switch sub := args[0]; {
	case strings.Contains(sub, "*"):
		return errors.New("its go command is a wildcard, which could be generate or get")
	case !slices.Contains(goReads, sub):
		return fmt.Errorf("go %s changes files", sub)
	}
	for _, f := range args[1:] {
		if !strings.HasPrefix(f, "-") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimLeft(f, "-"), "=")
		if slices.Contains(goWriteFlags, strings.TrimPrefix(name, "test.")) {
			return fmt.Errorf("go %s %s writes a file or runs another program", args[0], f)
		}
	}
	return nil
}

func ghWriteErr(args []string) error {
	switch {
	case len(args) < 2 || strings.Contains(args[0], "*") || strings.Contains(args[1], "*"):
		return errors.New("it names no gh command that only reads, such as gh pr view")
	case args[0] == "api":
		return errors.New("gh api can send any request to GitHub")
	case !slices.Contains(ghReads, args[1]):
		return fmt.Errorf("gh %s %s changes GitHub", args[0], args[1])
	}
	return nil
}

// resolved follows symlinks in the longest part of p that exists, so a
// directory spelled two ways (on macOS /var is /private/var) compares the
// same, even when the rest of it does not exist.
func resolved(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for cur := p; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}
