package review

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// toolingKind is one kind of repo tooling a builder must not change unless
// its ticket asks: a builder once added Makefile targets and README rows to
// a team's repo so afm's default checks would pass. asks finds the words in
// a ticket's criteria that ask for a change of this kind.
type toolingKind struct {
	name string
	is   func(file string) bool
	asks *regexp.Regexp
}

var toolingKinds = []toolingKind{
	{name: "a Makefile", asks: regexp.MustCompile(`(?i)\b(makefiles?|make targets?)\b`), is: func(f string) bool {
		base := path.Base(f)
		return base == "Makefile" || base == "makefile" || base == "GNUmakefile" || path.Ext(base) == ".mk"
	}},
	{name: "CI config", asks: regexp.MustCompile(`(?i)\b(ci|workflows?|pipelines?)\b`), is: func(f string) bool {
		return strings.HasPrefix(f, ".github/workflows/") || strings.HasPrefix(f, ".circleci/") ||
			strings.HasPrefix(f, ".buildkite/") || f == ".gitlab-ci.yml" || f == "Jenkinsfile" || f == "azure-pipelines.yml"
	}},
	{name: "linter config", asks: regexp.MustCompile(`(?i)\b(lint|linters?|linting|formatters?|pre-commit)\b`), is: func(f string) bool {
		base := path.Base(f)
		for _, prefix := range []string{".golangci.", ".eslintrc", "eslint.config.", ".prettierrc", "prettier.config.",
			".stylelintrc", ".markdownlint", ".pre-commit-config.", "biome.json"} {
			if strings.HasPrefix(base, prefix) {
				return true
			}
		}
		return base == "ruff.toml" || base == ".ruff.toml" || base == ".flake8" || base == ".pylintrc"
	}},
	{name: "a README", asks: regexp.MustCompile(`(?i)\breadmes?\b`), is: func(f string) bool {
		return strings.HasPrefix(strings.ToUpper(path.Base(f)), "README")
	}},
}

// toolingChange is one changed file on the branch: the lines it adds and
// removes, and the messages of the commits that touch it.
type toolingChange struct {
	File           string
	Added, Removed []string
	Messages       string
}

// toolingAllowed starts the note left on a tooling change the criteria do
// not name but the gate allowed, so the pull request says which rule decided.
const toolingAllowed = "Tooling change allowed: "

// loosens finds an added line that makes a check tolerate failure or skip
// code, which is never extending the repo's setup.
var loosens = regexp.MustCompile(`(?i)continue-on-error:\s*true|allow_failure:\s*true|\|\|\s*(true|exit 0|:)\s*$|` +
	`\bif:\s*false\b|--?skip|\bskip-(dirs|files)\b|exclude|ignore|nolint|\bdisable`)

// toolingFindings judges each changed file that is repo tooling of a kind the
// criteria do not ask for. A change that only extends the repo's own setup
// for the code the ticket adds (a new module's target, CI step or docs), or
// keeps it in step with the ticket's code (re-pins a name the code replaced),
// with the reason in a commit, passes with a should-fix note: ORBIT's tickets
// once stalled when review required such a change and this rule refused it,
// and the narrower rule decides. Anything made for afm's checks, loosening a
// check, or otherwise changing the existing setup is a must-fix. It is
// enforced here, not left to the reviewer's judgment. targets are the make
// targets afm's checks run; names are what the ticket's code removes and adds.
func toolingFindings(changes []toolingChange, criteria string, targets []string, names codeNames) []Finding {
	var out []Finding
	for _, c := range changes {
		for _, k := range toolingKinds {
			if !k.is(c.File) || k.asks.MatchString(criteria) {
				continue
			}
			out = append(out, judgeTooling(c, k, targets, names))
			break
		}
	}
	return out
}

func judgeTooling(c toolingChange, k toolingKind, targets []string, names codeNames) Finding {
	f := judgeToolingRule(c, k, targets, names)
	f.Rule = "tooling/" + k.name + "/" + f.Rule
	return f
}

// judgeToolingRule is judgeTooling with Rule the rule's own short name, so
// a person's waiver of one rule's finding does not cover another's.
func judgeToolingRule(c toolingChange, k toolingKind, targets []string, names codeNames) Finding {
	must := func(rule, why string) Finding {
		return Finding{Severity: MustFix, File: c.File, Rule: rule, Summary: fmt.Sprintf("changes %s, which the ticket's criteria do not ask for, "+
			"and %s. Tooling may change only to extend the repo's own setup for the code the ticket adds, or to keep it in "+
			"step with the ticket's code; never to make afm's checks run or pass: undo it, and report a check that cannot "+
			"run as blocked", k.name, why)}
	}
	forAFM := "so it is a change to make afm's checks run or pass"
	readme := k.name == "a README"
	if t := addedTarget(c, targets); t != "" && !readme {
		return must("target", fmt.Sprintf("adds the %q target that afm's checks run, %s", t, forAFM))
	}
	if l := firstMatch(uncommented(c.Added), loosens); l != "" && !readme {
		return must("loosens", fmt.Sprintf("loosens or skips a check (%q), %s", strings.TrimSpace(l), forAFM))
	}
	if l := firstReplaced(c, names); l != "" && !readme {
		return must("rewrites", fmt.Sprintf("removes or rewrites %q, and no name the ticket's code adds, renames or removes accounts for it: "+
			"it neither extends the repo's setup for the code the ticket adds nor keeps it in step with the ticket's code",
			strings.TrimSpace(l)))
	}
	if !k.asks.MatchString(c.Messages) && !strings.Contains(strings.ToLower(c.Messages), strings.ToLower(path.Base(c.File))) {
		return must("no-reason", fmt.Sprintf("no commit touching it says why: state why in the commit message, naming %s", k.name))
	}
	if old, repl := firstRepin(c, names); old != "" {
		return Finding{Severity: ShouldFix, File: c.File, Rule: "repin", Summary: toolingAllowed + fmt.Sprintf("%s changes only to keep the "+
			"repo's own setup in step with the ticket's code (it re-pins %q to %q), with the reason in its commit. The "+
			"narrower rule decided (keep the repo's setup in step with the ticket's code) over the broader one (no tooling "+
			"changes the criteria do not name)", k.name, old, repl)}
	}
	return Finding{Severity: ShouldFix, File: c.File, Rule: "extends", Summary: toolingAllowed + fmt.Sprintf("%s changes only to extend the "+
		"repo's own setup for the code the ticket adds, with the reason in its commit. The narrower rule decided "+
		"(extend the repo's setup for new code) over the broader one (no tooling changes the criteria do not name)", k.name)}
}

// makeTargetLine is a make rule's first line, "name: prerequisites", and not
// a variable set with ":=".
var makeTargetLine = regexp.MustCompile(`^([A-Za-z0-9_.\-/]+)\s*:([^=]|$)`)

// addedTarget is a target afm's checks run that the change adds to a
// Makefile which did not have it.
func addedTarget(c toolingChange, targets []string) string {
	removed := map[string]bool{}
	for _, l := range c.Removed {
		if m := makeTargetLine.FindStringSubmatch(l); m != nil {
			removed[m[1]] = true
		}
	}
	for _, l := range c.Added {
		m := makeTargetLine.FindStringSubmatch(l)
		if m != nil && !removed[m[1]] && slices.Contains(targets, m[1]) {
			return m[1]
		}
	}
	return ""
}

// firstReplaced is a removed line that no added line extends or re-pins:
// extending is keeping the line and adding to its end, as a new prerequisite
// does. A removed comment checks nothing, so rewriting it is never replacing.
func firstReplaced(c toolingChange, names codeNames) string {
	for _, r := range uncommented(c.Removed) {
		kept := strings.TrimRight(r, " \t")
		extended := slices.ContainsFunc(c.Added, func(a string) bool { return strings.HasPrefix(a, kept) })
		repinned := slices.ContainsFunc(c.Added, func(a string) bool { old, _ := repinOf(r, a, names); return old != "" })
		if !extended && !repinned {
			return r
		}
	}
	return ""
}

// firstRepin is the first name a removed line re-pins, and its replacement.
func firstRepin(c toolingChange, names codeNames) (old, repl string) {
	for _, r := range uncommented(c.Removed) {
		for _, a := range c.Added {
			if old, repl := repinOf(r, a, names); old != "" {
				return old, repl
			}
		}
	}
	return "", ""
}

// nameToken is a name a tooling line may refer to: a test, a file path or a
// package path such as ./internal/store/... .
var nameToken = regexp.MustCompile(`[A-Za-z0-9_][A-Za-z0-9_./-]*`)

// repinOf reports whether added is removed with at least one name swapped,
// from one the ticket's code removes to one it adds, and returns the first
// swap. Outside quoted strings only such swaps may change, so a re-pin cannot
// also drop a flag or a step. A quoted string (an echo or error message, a
// step name) may change its wording too: an error line re-pinned its
// test and changed the ticket key in its message, and was refused. A flag
// added or dropped inside quotes is still refused, as a quoted command may
// carry one.
func repinOf(removed, added string, names codeNames) (old, repl string) {
	ro, rq := splitQuoted(removed)
	ao, aq := splitQuoted(added)
	old, repl, ok := onlySwaps(ro, ao, names)
	if !ok || len(rq) != len(aq) {
		return "", ""
	}
	for i := range rq {
		if rq[i] == aq[i] {
			continue
		}
		if !slices.Equal(flagWord.FindAllString(rq[i], -1), flagWord.FindAllString(aq[i], -1)) {
			return "", ""
		}
		if o, r := swapIn(rq[i], aq[i], names); old == "" {
			old, repl = o, r
		}
	}
	return old, repl
}

// onlySwaps reports whether added is removed with only names swapped, each
// from one the ticket's code removes to one it adds, and returns the first.
func onlySwaps(removed, added string, names codeNames) (old, repl string, ok bool) {
	if nameToken.ReplaceAllString(removed, "\x00") != nameToken.ReplaceAllString(added, "\x00") {
		return "", "", false
	}
	rs, as := nameToken.FindAllString(removed, -1), nameToken.FindAllString(added, -1)
	for i := range rs {
		if rs[i] == as[i] {
			continue
		}
		if !names.gone[normalName(rs[i])] || !names.added[normalName(as[i])] {
			return "", "", false
		}
		if old == "" {
			old, repl = rs[i], as[i]
		}
	}
	return old, repl, true
}

// swapIn is the first name the ticket's code removes that a quoted string
// drops, and the first name the code adds that it gains in its place.
func swapIn(removed, added string, names codeNames) (old, repl string) {
	rs, as := nameToken.FindAllString(removed, -1), nameToken.FindAllString(added, -1)
	for _, r := range rs {
		if names.gone[normalName(r)] && !slices.Contains(as, r) {
			old = r
			break
		}
	}
	for _, a := range as {
		if names.added[normalName(a)] && !slices.Contains(rs, a) {
			repl = a
			break
		}
	}
	if old == "" || repl == "" {
		return "", ""
	}
	return old, repl
}

// flagWord is a command-line flag such as -race or --skip.
var flagWord = regexp.MustCompile(`(^|\s)--?[A-Za-z][A-Za-z0-9_-]*`)

// splitQuoted is line with each single- or double-quoted string replaced by
// a marker, and the strings' contents in order. An unclosed quote, such as an
// apostrophe in unquoted text, leaves the rest of the line unquoted.
func splitQuoted(line string) (outer string, quoted []string) {
	var b strings.Builder
	for i := 0; i < len(line); i++ {
		q := line[i]
		if q != '"' && q != '\'' {
			b.WriteByte(q)
			continue
		}
		end := closingQuote(line, i)
		if end < 0 {
			b.WriteString(line[i:])
			break
		}
		quoted = append(quoted, line[i+1:end])
		b.WriteString(string(q) + "\x01" + string(q))
		i = end
	}
	return b.String(), quoted
}

// closingQuote is the index of the quote closing the one at start, or -1. A
// backslash escapes a double quote, as in a shell.
func closingQuote(line string, start int) int {
	q := line[start]
	for j := start + 1; j < len(line); j++ {
		switch {
		case q == '"' && line[j] == '\\':
			j++
		case line[j] == q:
			return j
		}
	}
	return -1
}

// normalName is a name without the trailing "/..." or "/" a package path
// carries on a command line.
func normalName(s string) string {
	return strings.TrimRight(s, "./")
}

// uncommented drops whole-line comments, which check nothing.
func uncommented(lines []string) []string {
	var out []string
	for _, l := range lines {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			out = append(out, l)
		}
	}
	return out
}

// codeNames are the names the ticket's code removes and adds: tests and
// other identifiers, files, and the directories that hold them. Only a
// re-pin from a gone name to an added one keeps tooling in step with it.
type codeNames struct{ gone, added map[string]bool }

// ticketCodeNames reads the names the branch's code, not its tooling,
// removes and adds since it left base.
func ticketCodeNames(ctx context.Context, dir, base string) (codeNames, error) {
	diff, err := git(ctx, dir, "diff", "-U0", "--no-renames", base+"...HEAD")
	if err != nil {
		return codeNames{}, err
	}
	files, err := git(ctx, dir, "ls-tree", "-r", "--name-only", "HEAD")
	if err != nil {
		return codeNames{}, err
	}
	return codeNamesFrom(diff, strings.Fields(files)), nil
}

// codeNamesFrom reads names from a no-renames diff: a name is gone when
// removed lines carry it and added lines do not, and added the other way
// round. A deleted file is gone, and so is its directory once head, the
// files at HEAD, has none left in it.
func codeNamesFrom(diff string, head []string) codeNames {
	d := parseCodeDiff(diff)
	n := codeNames{gone: map[string]bool{}, added: map[string]bool{}}
	for t := range d.removed {
		if !d.added[t] {
			n.gone[t] = true
		}
	}
	for t := range d.added {
		if !d.removed[t] {
			n.added[t] = true
		}
	}
	for _, f := range d.deleted {
		n.gone[f] = true
		if dir := path.Dir(f); dir != "." && !slices.ContainsFunc(head, func(h string) bool { return strings.HasPrefix(h, dir+"/") }) {
			n.gone[dir] = true
		}
	}
	for _, f := range d.created {
		n.added[f] = true
		if dir := path.Dir(f); dir != "." {
			n.added[dir] = true
		}
	}
	return n
}

// codeDiff is a diff's code changes, leaving tooling out: the names its
// removed and added lines carry, and the files it deletes and creates.
type codeDiff struct {
	removed, added   map[string]bool
	deleted, created []string
	file             string
	skip             bool
}

func parseCodeDiff(diff string) codeDiff {
	d := codeDiff{removed: map[string]bool{}, added: map[string]bool{}}
	for line := range strings.Lines(diff) {
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "diff --git "):
			d.file, d.skip = "", false
		case strings.HasPrefix(line, "--- "):
			d.file = strings.TrimPrefix(line[4:], "a/")
		case strings.HasPrefix(line, "+++ "):
			d.header(line[4:])
		case d.skip || line == "" || strings.HasPrefix(line, "@@"):
		case line[0] == '-':
			addTokens(d.removed, line[1:])
		case line[0] == '+':
			addTokens(d.added, line[1:])
		}
	}
	return d
}

// header reads a file's "+++" line, to, after its "---" line set file.
func (d *codeDiff) header(to string) {
	from := d.file
	if to != "/dev/null" {
		d.file = strings.TrimPrefix(to, "b/")
	}
	if d.skip = isTooling(d.file); d.skip {
		return
	}
	switch {
	case to == "/dev/null":
		d.deleted = append(d.deleted, d.file)
	case from == "/dev/null":
		d.created = append(d.created, d.file)
	}
}

func addTokens(set map[string]bool, line string) {
	for _, t := range nameToken.FindAllString(line, -1) {
		set[normalName(t)] = true
	}
}

func firstMatch(lines []string, re *regexp.Regexp) string {
	for _, l := range lines {
		if re.MatchString(l) {
			return l
		}
	}
	return ""
}

// makeTargets are the make targets the checks run, such as lint for
// "make lint".
func makeTargets(checks []Check) []string {
	var out []string
	for _, c := range checks {
		fields := strings.Fields(c.Command)
		if len(fields) == 0 || fields[0] != "make" {
			continue
		}
		for i := 1; i < len(fields); i++ {
			f := fields[i]
			switch {
			case f == "-C" || f == "-f":
				i++
			case strings.HasPrefix(f, "-") || strings.Contains(f, "="):
			default:
				out = append(out, f)
			}
		}
	}
	return out
}

// toolingChanges reads each changed file's added and removed lines and the
// messages of the commits that touch it.
func toolingChanges(ctx context.Context, dir, base string, files []string) ([]toolingChange, error) {
	var out []toolingChange
	for _, f := range files {
		if !isTooling(f) {
			out = append(out, toolingChange{File: f})
			continue
		}
		diff, err := git(ctx, dir, "diff", "-U0", base+"...HEAD", "--", f)
		if err != nil {
			return nil, err
		}
		msgs, err := git(ctx, dir, "log", "--format=%B", base+"..HEAD", "--", f)
		if err != nil {
			return nil, err
		}
		c := toolingChange{File: f, Messages: msgs}
		c.Added, c.Removed = diffLines(diff)
		out = append(out, c)
	}
	return out, nil
}

func isTooling(f string) bool {
	return slices.ContainsFunc(toolingKinds, func(k toolingKind) bool { return k.is(f) })
}

// diffLines splits a unified diff's hunks into added and removed lines,
// skipping the file headers before the first hunk.
func diffLines(diff string) (added, removed []string) {
	inHunk := false
	for line := range strings.Lines(diff) {
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		case !inHunk:
		case strings.HasPrefix(line, "+"):
			added = append(added, line[1:])
		case strings.HasPrefix(line, "-"):
			removed = append(removed, line[1:])
		}
	}
	return added, removed
}

// outputKinds are check and tool output a branch must not carry unless its
// ticket asks: logs a check or its stack wrote in the worktree once reached a
// pull request, past QA and review.
var outputKinds = []toolingKind{
	{name: "a log", asks: regexp.MustCompile(`(?i)\blog\s*files?\b|\blogs?\b`), is: func(f string) bool {
		return path.Ext(f) == ".log" || strings.Contains("/"+f, "/.logs/")
	}},
	{name: "a coverage file", asks: regexp.MustCompile(`(?i)\bcoverage\b`), is: func(f string) bool {
		base := path.Base(f)
		return base == "coverage.out" || base == "cover.out" || base == ".coverage" || base == "lcov.info" ||
			base == "coverage.xml" || path.Ext(base) == ".coverprofile" ||
			strings.Contains("/"+f, "/coverage/") || strings.Contains("/"+f, "/htmlcov/")
	}},
	{name: "build output", asks: regexp.MustCompile(`(?i)\bbuild output\b`), is: func(f string) bool {
		return path.Ext(f) == ".pyc" || path.Ext(f) == ".test" || strings.Contains("/"+f, "/__pycache__/") ||
			strings.Contains("/"+f, "/.pytest_cache/") || strings.Contains("/"+f, "/.nyc_output/")
	}},
}

// outputFindings is a must-fix finding for each changed file that is check
// or tool output of a kind the criteria do not ask for.
func outputFindings(changed []string, criteria string) []Finding {
	var out []Finding
	for _, f := range changed {
		for _, k := range outputKinds {
			if !k.is(f) || k.asks.MatchString(criteria) {
				continue
			}
			out = append(out, Finding{Severity: MustFix, File: f, Rule: "output/" + k.name, Summary: fmt.Sprintf(
				"adds or changes %s, which is check or tool output the ticket's criteria do not ask for; "+
					"a pull request must not carry it", k.name)})
			break
		}
	}
	return out
}

// changedFiles lists the files the branch changes since it left base.
func changedFiles(ctx context.Context, dir, base string) ([]string, error) {
	out, err := git(ctx, dir, "diff", "--name-only", base+"...HEAD")
	if err != nil {
		return nil, err
	}
	var files []string
	for line := range strings.Lines(out) {
		if f := strings.TrimRight(line, "\n"); f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}
