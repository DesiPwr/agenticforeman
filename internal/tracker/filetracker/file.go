package filetracker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ticket is one ticket file. The file is front matter between two "---"
// lines, then the description as Markdown:
//
//	---
//	title: Build the invoice page
//	status: Todo
//	project: Billing
//	parent: T-1
//	priority: 2
//	labels: billing, ui
//	blocked_by: T-3, T-4
//	related: T-9
//	---
//	## Acceptance criteria
//
//	* It lists every invoice
type ticket struct {
	key         string
	number      int // from the key, for ordering
	title       string
	status      string
	project     string
	parent      string
	priority    int
	labels      []string
	blockedBy   []string
	related     []string
	description string
}

func parse(key string, number int, data []byte) (ticket, error) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return ticket{}, errors.New(`no front matter: the file must start with a "---" line`)
	}
	head, desc, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		head, ok = strings.CutSuffix(rest, "\n---")
	}
	if !ok {
		return ticket{}, errors.New(`front matter is not closed by a "---" line`)
	}
	t := ticket{key: key, number: number, description: desc}
	for _, line := range strings.Split(head, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if err := t.set(line); err != nil {
			return ticket{}, err
		}
	}
	return t, nil
}

func (t *ticket) set(line string) error {
	name, value, ok := strings.Cut(line, ":")
	if !ok {
		return fmt.Errorf("front matter line %q has no colon", line)
	}
	value = strings.TrimSpace(value)
	switch strings.TrimSpace(name) {
	case "title":
		t.title = value
	case "status":
		t.status = value
	case "project":
		t.project = value
	case "parent":
		t.parent = value
	case "priority":
		p, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("priority %q is not a number", value)
		}
		t.priority = p
	case "labels":
		t.labels = list(value)
	case "blocked_by":
		t.blockedBy = list(value)
	case "related":
		t.related = list(value)
	default:
		return fmt.Errorf("unknown front matter field %q", strings.TrimSpace(name))
	}
	return nil
}

func list(value string) []string {
	var out []string
	for _, v := range strings.Split(value, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (t ticket) format() []byte {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "title: %s\nstatus: %s\n", t.title, t.status)
	field := func(name, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%s: %s\n", name, value)
		}
	}
	field("project", t.project)
	field("parent", t.parent)
	if t.priority != 0 {
		field("priority", strconv.Itoa(t.priority))
	}
	field("labels", strings.Join(t.labels, ", "))
	field("blocked_by", strings.Join(t.blockedBy, ", "))
	field("related", strings.Join(t.related, ", "))
	b.WriteString("---\n")
	b.WriteString(t.description)
	return []byte(b.String())
}

// writeAtomic replaces path in one rename, so a reader never sees half a file.
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".afm-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	// Tickets are shared with the team like any file in the repo, not secrets.
	if err := os.Chmod(tmp, 0o644); err != nil { //nolint:gosec // G302: see above
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
