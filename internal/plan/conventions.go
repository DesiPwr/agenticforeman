package plan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Where a naming rule came from, when not a CLAUDE.md file.
const (
	FromPack = "pack"
	FromAfm  = "afm"
)

// NameRule is one naming template the plan applies and where it came from:
// the CLAUDE.md file it was quoted from, the pack, or afm's own shape (an
// empty Template).
type NameRule struct {
	Template string `json:"template,omitempty"`
	From     string `json:"from"`
	Quote    string `json:"quote,omitempty"`
}

// Naming is the branch, pull request title and commit subject shapes a plan
// is approved with. Note says why CLAUDE.md was not used, when it was not.
type Naming struct {
	Branch NameRule `json:"branch"`
	Title  NameRule `json:"pr_title"`
	Commit NameRule `json:"commit"`
	Note   string   `json:"note,omitempty"`
}

// Shapes are the approved templates, for the conductor to apply.
func (n Naming) Shapes() naming.Shapes {
	return naming.Shapes{Branch: n.Branch.Template, Title: n.Title.Template, Commit: n.Commit.Template}
}

// ConventionFile is one CLAUDE.md file the architect reads: its path as the
// plan shows it (relative to the repo inside it, absolute outside) and text.
type ConventionFile struct {
	Path string
	Text string
}

// maxConventionBytes caps each file read, so a huge file cannot fill the
// architect's prompt.
const maxConventionBytes = 64 << 10

// maxImportDepth is how many @imports deep a file is followed, as Claude
// Code follows them.
const maxImportDepth = 5

// skipDirs are directories never searched for CLAUDE.md files: other
// people's code, or not code at all.
var skipDirs = []string{"node_modules", "vendor", "dist", "build"}

// ReadConventionFiles reads the CLAUDE.md files git tracks in repo, at the
// top first, and the operator's global one under home (none when home is
// empty), each followed by the files it imports with "@path" lines. Nothing
// inside a checkout nested in repo is read.
func ReadConventionFiles(ctx context.Context, repo, home string) ([]ConventionFile, error) {
	r := convReader{repo: repo, home: home, seen: map[string]bool{}}
	paths, err := repoClaudeFiles(ctx, repo)
	if err != nil {
		return nil, err
	}
	if home != "" {
		paths = append(paths, filepath.Join(home, ".claude", "CLAUDE.md"))
	}
	for _, p := range paths {
		if err := r.read(p, 0); err != nil {
			return nil, err
		}
	}
	return r.files, nil
}

// repoClaudeFiles finds the repo's CLAUDE.md files, the top one first. Only
// files git tracks count: a walk of the tree also finds the checkouts kept
// inside it, such as Claude Code's agent worktrees under .claude/worktrees,
// each with its own CLAUDE.md files. A plan for such a repo once read 91 of
// them and its prompt was too long to send.
func repoClaudeFiles(ctx context.Context, repo string) ([]string, error) {
	//nolint:gosec // G204: git with afm's own arguments; repo is the operator's clone.
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "ls-files", "-z", "--cached", "--", "CLAUDE.md", "**/CLAUDE.md")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	listed, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("find the repo's CLAUDE.md files: git ls-files: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var out []string
	for _, rel := range strings.Split(string(listed), "\x00") {
		if path.Base(rel) != "CLAUDE.md" || slices.ContainsFunc(strings.Split(rel, "/"), isSkipDir) {
			continue
		}
		out = append(out, filepath.Join(repo, filepath.FromSlash(rel)))
	}
	slices.SortStableFunc(out, func(a, b string) int { return strings.Count(a, "/") - strings.Count(b, "/") })
	return out, nil
}

func isSkipDir(name string) bool { return slices.Contains(skipDirs, name) }

// inNestedCheckout reports whether p, inside repo, sits in a directory below
// repo's top that has its own .git: another checkout or a worktree, whose
// files are not the repo's, however a file reached them.
func inNestedCheckout(repo, p string) bool {
	rel, err := filepath.Rel(repo, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	for dir := filepath.Dir(p); dir != repo && len(dir) > len(repo); dir = filepath.Dir(dir) {
		//nolint:gosec // G703: only checks for .git in directories inside the operator's repo.
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
	}
	return false
}

type convReader struct {
	repo, home string
	seen       map[string]bool
	files      []ConventionFile
}

// read adds the file at p, if there is one, then what it imports.
func (r *convReader) read(p string, depth int) error {
	if r.seen[p] || depth > maxImportDepth || inNestedCheckout(r.repo, p) {
		return nil
	}
	r.seen[p] = true
	data, err := os.ReadFile(p) //nolint:gosec // G304: CLAUDE.md files the operator's repo and home name.
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", p, err)
	}
	if len(data) > maxConventionBytes {
		data = data[:maxConventionBytes]
	}
	text := string(data)
	r.files = append(r.files, ConventionFile{Path: r.show(p), Text: text})
	for _, line := range strings.Split(text, "\n") {
		if imp, ok := r.imported(p, strings.TrimSpace(line)); ok {
			if err := r.read(imp, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// imported is the file an "@path" line names, resolved from the importing
// file's directory, or from home for "~/".
func (r *convReader) imported(from, line string) (string, bool) {
	ref, ok := strings.CutPrefix(line, "@")
	if !ok || ref == "" || strings.ContainsAny(ref, " \t") {
		return "", false
	}
	if rest, ok := strings.CutPrefix(ref, "~/"); ok {
		if r.home == "" {
			return "", false
		}
		return filepath.Join(r.home, rest), true
	}
	if filepath.IsAbs(ref) {
		return ref, true
	}
	return filepath.Join(filepath.Dir(from), ref), true
}

func (r *convReader) show(p string) string {
	if rel, err := filepath.Rel(r.repo, p); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return p
}

const conventionsQuestion = "Which branch, pull request title and commit subject shapes do the repo's CLAUDE.md files state?"

type ruleReply struct {
	Template string `json:"template"`
	File     string `json:"file,omitempty"`
	Quote    string `json:"quote,omitempty"`
}

type conventionsReply struct {
	Branch ruleReply `json:"branch"`
	Title  ruleReply `json:"pr_title"`
	Commit ruleReply `json:"commit"`
	Reason string    `json:"reason"`
}

// Conventions asks the architect which naming templates files state. A
// shape they do not state has an empty Template. Each one stated is checked
// in code: a valid template, quoted word for word from a file it was given.
func (a *Architect) Conventions(ctx context.Context, files []ConventionFile) (Naming, error) {
	var got Naming
	var body strings.Builder
	body.WriteString(conventionsQuestion + "\n\nWrite each as a template with these fields: {type} (feat, fix and the other " +
		"conventional commit types), {scope}, {KEY} (the ticket key as written, such as XY-12), {key} (the key in lower case), " +
		"{summary} (the ticket title's text) and {slug} (the summary in lower case words joined by -). " +
		"A branch needs {KEY} or {key} and no {summary}. Leave a template empty when the files do not state that shape; " +
		"never invent one. For each template you give, name the file and quote, word for word, the line it comes from. " +
		"Where files disagree, the repo's own files win over the operator's.\n")
	for _, f := range files {
		fmt.Fprintf(&body, "\n--- %s ---\n%s\n", f.Path, f.Text)
	}
	_, err := a.ask(ctx, ask{
		kind:     store.DecisionPlan,
		question: conventionsQuestion,
		body:     body.String(),
		format:   `{"branch": {"template": "", "file": "", "quote": ""}, "pr_title": {"template": "", "file": "", "quote": ""}, "commit": {"template": "", "file": "", "quote": ""}, "reason": "<one or two sentences>"}`,
		large:    func() string { return conventionSizes(files) },
		check: func(text string) (string, string, error) {
			n, reason, err := checkConventions(text, files)
			if err != nil {
				return "", "", err
			}
			got = n
			return fmt.Sprintf("branch=%s, pr_title=%s, commit=%s", orNoneText(n.Branch.Template),
				orNoneText(n.Title.Template), orNoneText(n.Commit.Template)), reason, nil
		},
	})
	return got, err
}

// conventionSizes names the convention files read and their sizes, the
// largest first, for a prompt too large to send.
func conventionSizes(files []ConventionFile) string {
	sorted := slices.Clone(files)
	slices.SortStableFunc(sorted, func(a, b ConventionFile) int { return len(b.Text) - len(a.Text) })
	const shown = 20
	parts := make([]string, 0, shown+1)
	for i, f := range sorted {
		if i == shown {
			parts = append(parts, fmt.Sprintf("and %d more", len(sorted)-shown))
			break
		}
		parts = append(parts, fmt.Sprintf("%s (%d bytes)", f.Path, len(f.Text)))
	}
	return fmt.Sprintf("%d CLAUDE.md files and their imports: %s", len(files), strings.Join(parts, ", "))
}

func orNoneText(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func checkConventions(text string, files []ConventionFile) (Naming, string, error) {
	var r conventionsReply
	if err := decodeStrict(text, &r); err != nil {
		return Naming{}, "", err
	}
	if strings.TrimSpace(r.Reason) == "" {
		return Naming{}, "", errors.New("the reply gives no reason")
	}
	var n Naming
	for _, c := range []struct {
		name   string
		branch bool
		in     ruleReply
		out    *NameRule
	}{{"branch", true, r.Branch, &n.Branch}, {"pr_title", false, r.Title, &n.Title}, {"commit", false, r.Commit, &n.Commit}} {
		rule, err := checkRule(c.in, c.branch, files)
		if err != nil {
			return Naming{}, "", fmt.Errorf("%s: %w", c.name, err)
		}
		*c.out = rule
	}
	return n, r.Reason, nil
}

// checkRule holds one template to its quote: the file must be one read, and
// the quote must be in it, so a person approving the plan sees where each
// template came from.
func checkRule(in ruleReply, branch bool, files []ConventionFile) (NameRule, error) {
	if strings.TrimSpace(in.Template) == "" {
		return NameRule{}, nil
	}
	if err := naming.Check(in.Template, branch); err != nil {
		return NameRule{}, fmt.Errorf("template %q %w", in.Template, err)
	}
	if strings.TrimSpace(in.Quote) == "" {
		return NameRule{}, fmt.Errorf("template %q has no quote", in.Template)
	}
	i := slices.IndexFunc(files, func(f ConventionFile) bool { return f.Path == in.File })
	if i < 0 {
		return NameRule{}, fmt.Errorf("file %q is not one of the files given", in.File)
	}
	if !strings.Contains(squash(files[i].Text), squash(in.Quote)) {
		return NameRule{}, fmt.Errorf("the quote %q is not in %s", in.Quote, in.File)
	}
	return NameRule{Template: in.Template, From: in.File, Quote: strings.TrimSpace(in.Quote)}, nil
}

// squash collapses runs of white space, so a quote matches across a wrapped
// line.
func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// fillNaming fills each rule CLAUDE.md left empty from the pack, then afm.
func fillNaming(n Naming, pack naming.Shapes) Naming {
	for _, c := range []struct {
		rule *NameRule
		pack string
	}{{&n.Branch, pack.Branch}, {&n.Title, pack.Title}, {&n.Commit, pack.Commit}} {
		switch {
		case c.rule.Template != "":
		case c.pack != "":
			*c.rule = NameRule{Template: c.pack, From: FromPack}
		default:
			*c.rule = NameRule{From: FromAfm}
		}
	}
	return n
}

// naming asks the architect for the shapes the CLAUDE.md files of the repo
// in dir state and fills the rest from the pack and afm. With no CLAUDE.md
// file there is nothing to ask.
func (p *Planner) naming(ctx context.Context, dir string) (Naming, error) {
	files, err := ReadConventionFiles(ctx, dir, p.cfg.Home)
	if err != nil {
		return Naming{}, fmt.Errorf("plan: %w", err)
	}
	if len(files) == 0 {
		return fillNaming(Naming{}, p.cfg.Pack), nil
	}
	n, err := p.arch.Conventions(ctx, files)
	if errors.Is(err, ErrNeedsPerson) {
		n = Naming{Note: "the architect could not read the shapes from CLAUDE.md, so a person was asked"}
	} else if err != nil {
		return Naming{}, err
	}
	return fillNaming(n, p.cfg.Pack), nil
}

// nameTickets gives each planned ticket the branch and title it will get,
// in the shapes of the repo it is built in.
func nameTickets(pl *Plan) {
	for i := range pl.Tickets {
		e := &pl.Tickets[i]
		shapes := pl.ShapesFor(e.Repo)
		e.Branch, e.PRTitle = shapes.BranchName(e.Key, e.Title), shapes.PRTitle(e.Key, e.Title)
	}
}
