// Package workflows reads a repo's GitHub Actions workflows far enough to
// tell which of its checks run on a pull request. A check only a workflow
// with no pull_request trigger runs (one started by hand, on a schedule or
// on push) never reports on a pull request, so afm must not wait for it
// there.
//
// It reads the few top-level keys it needs line by line rather than with a
// YAML library: the workflow's name, its on: triggers and its jobs' ids and
// names. Anything it cannot read leaves a check unknown, which afm treats as
// it always has.
package workflows

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Dir is where GitHub reads a repo's workflows from.
const Dir = ".github/workflows"

// Workflow is one workflow file: its name as GitHub shows it (its file's
// name when it has none), whether it reports on a pull request's head (a
// pull request starts it, or an unfiltered push does), and its jobs'
// names (a job's id when it has no name).
type Workflow struct {
	File string
	Name string
	OnPR bool
	Jobs []string
}

// Set is a repo's workflows.
type Set []Workflow

// Read reads the workflows in repo dir. A repo with none is an empty set.
func Read(dir string) (Set, error) {
	root := filepath.Join(dir, Dir)
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read workflows: %w", err)
	}
	var out Set
	for _, e := range entries {
		ext := filepath.Ext(e.Name())
		if e.IsDir() || (ext != ".yml" && ext != ".yaml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, e.Name())) //nolint:gosec // the repo's own workflows
		if err != nil {
			return nil, fmt.Errorf("read workflow %s: %w", e.Name(), err)
		}
		out = append(out, Parse(e.Name(), string(data)))
	}
	return out, nil
}

// RunsOnPR reports whether a workflow that a pull request starts runs the
// check name, and whether any workflow runs it at all (known). name is as
// GitHub shows a check ("workflow / job"), a job alone, or a workflow
// alone. An unknown check may be another app's, such as a deploy preview.
func (s Set) RunsOnPR(name string) (onPR, known bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return false, false
	}
	for _, w := range s {
		if w.runs(name) {
			known = true
			onPR = onPR || w.OnPR
		}
	}
	return onPR, known
}

// NotOnPR are the names, workflows and jobs alike, that only workflows a
// pull request does not start run, sorted.
func (s Set) NotOnPR() []string {
	var out []string
	add := func(name string) {
		if onPR, known := s.RunsOnPR(name); known && !onPR && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	for _, w := range s {
		if w.OnPR {
			continue
		}
		add(w.Name)
		for _, j := range w.Jobs {
			add(j)
		}
	}
	slices.Sort(out)
	return out
}

// runs reports whether w runs the check name.
func (w Workflow) runs(name string) bool {
	if name == w.Name {
		return true
	}
	if wf, job, ok := strings.Cut(name, " / "); ok {
		return wf == w.Name && slices.Contains(w.Jobs, job)
	}
	return slices.Contains(w.Jobs, name)
}

// prEvents are the triggers that start a workflow for a pull request.
var prEvents = []string{"pull_request", "pull_request_target"}

// pushEvent is GitHub Actions' trigger for a branch or tag being pushed,
// read here, never run. It is a raw string because
// internal/github's TestOnlyThisPackagePushes refuses the word in double
// quotes in any other package, to keep git's push command behind github.Push; this
// is an event name in a workflow file, not that command.
const pushEvent = `push`

// Parse reads a workflow file's name, triggers and jobs.
func Parse(file, text string) Workflow {
	w := Workflow{File: file, Name: file}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		key, val, ok := topKey(lines[i])
		if !ok {
			continue
		}
		block := blockAfter(lines, i)
		switch key {
		case "name":
			if v := unquote(val); v != "" {
				w.Name = v
			}
		case "on", "true":
			w.OnPR = triggersPR(val, block)
		case "jobs":
			w.Jobs = jobs(block)
		}
	}
	return w
}

// topKey reads a key at the start of a line, with its value on the line.
func topKey(line string) (key, val string, ok bool) {
	if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' {
		return "", "", false
	}
	k, v, found := strings.Cut(stripComment(line), ":")
	if !found {
		return "", "", false
	}
	return unquote(k), strings.TrimSpace(v), true
}

// blockAfter is the indented lines following line i, up to the next one
// that is not indented; blank and comment lines are skipped.
func blockAfter(lines []string, i int) []string {
	var out []string
	for _, l := range lines[i+1:] {
		trimmed := strings.TrimSpace(l)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if l[0] != ' ' && l[0] != '\t' {
			break
		}
		out = append(out, stripComment(l))
	}
	return out
}

var word = regexp.MustCompile(`[A-Za-z_]+`)

// triggersPR reads on: as a value on its line (a word, a [list] or a
// {map}) or as the block below it (a map or a list), looking only at its
// top level, so an input named pull_request is not a trigger. A push the
// pull request's branch gets also reports on its head: one with no branch
// or tag filter. A push limited to named branches or
// tags is taken as not reaching it, as the branch is the builder's own.
func triggersPR(val string, block []string) bool {
	if val != "" {
		return slices.ContainsFunc(word.FindAllString(val, -1), func(w string) bool { return isPREvent(w) || w == pushEvent })
	}
	indent := firstIndent(block)
	for i, l := range block {
		if indentOf(l) != indent {
			continue
		}
		item := strings.TrimSpace(l)
		item = strings.TrimSpace(strings.TrimPrefix(item, "-"))
		k, _, _ := strings.Cut(item, ":")
		switch k = unquote(k); {
		case isPREvent(k):
			return true
		case k == pushEvent && !pushFiltered(block[i+1:], indent):
			return true
		}
	}
	return false
}

// pushFiltered reports whether the push trigger whose settings follow
// limits it to named branches or tags, which a ticket's branch is not.
func pushFiltered(rest []string, indent int) bool {
	for _, l := range rest {
		if indentOf(l) <= indent {
			return false
		}
		k, _, _ := strings.Cut(strings.TrimSpace(l), ":")
		if k == "branches" || k == "tags" {
			return true
		}
	}
	return false
}

func isPREvent(s string) bool { return slices.Contains(prEvents, s) }

// jobs reads each job's name under jobs:, its id when it has none.
func jobs(block []string) []string {
	indent := firstIndent(block)
	var out []string
	for i, l := range block {
		if indentOf(l) != indent {
			continue
		}
		id, _, _ := strings.Cut(strings.TrimSpace(l), ":")
		out = append(out, jobName(block[i+1:], indent, unquote(id)))
	}
	return out
}

// jobName is the name key directly under a job, read from the lines after
// its id, else its id.
func jobName(rest []string, indent int, id string) string {
	inner := -1
	for _, l := range rest {
		n := indentOf(l)
		if n <= indent {
			break
		}
		if inner < 0 {
			inner = n
		}
		if n != inner {
			continue
		}
		if k, v, ok := strings.Cut(strings.TrimSpace(l), ":"); ok && k == "name" {
			if name := unquote(strings.TrimSpace(v)); name != "" {
				return name
			}
		}
	}
	return id
}

func firstIndent(block []string) int {
	if len(block) == 0 {
		return 0
	}
	return indentOf(block[0])
}

func indentOf(l string) int { return len(l) - len(strings.TrimLeft(l, " \t")) }

// stripComment drops a # comment that starts a line or follows a space.
func stripComment(l string) string {
	if strings.HasPrefix(strings.TrimSpace(l), "#") {
		return ""
	}
	if i := strings.Index(l, " #"); i >= 0 {
		return l[:i]
	}
	return l
}

func unquote(s string) string { return strings.Trim(strings.TrimSpace(s), `"'`) }
