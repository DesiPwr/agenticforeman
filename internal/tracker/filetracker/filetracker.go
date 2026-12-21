// Package filetracker is a tracker.Tracker kept in a directory of Markdown
// files, one per ticket, for teams with no tracker service. Tickets are keyed
// <prefix>-<number>, as in T-12, and live in T-12.md; comments go to
// T-12.comments.md so they never change the description afm builds from.
//
// One afm process owns the directory at a time. People may edit the files by
// hand between runs.
package filetracker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Config is the tracker's workflow. A new ticket with no status gets the
// first of Statuses; a blocker counts as finished in any of Done. With
// AnyStatus, a ticket file may hold a status outside Statuses (a pack's
// Backlog, say), which Statuses still bound for Create and MoveTo.
type Config struct {
	Prefix    string
	Statuses  []string
	Done      []string
	AnyStatus bool
	// Closed are statuses a ticket is closed in without its work done: a
	// blocker in one holds nobody.
	Closed []string
}

// Tracker is a directory of ticket files.
type Tracker struct {
	dir     string
	cfg     Config
	keyFile *regexp.Regexp
	// write stores one file; tests swap it to lose writes.
	write func(path string, data []byte) error
	mu    sync.Mutex
}

var prefixShape = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)

// New opens the tracker in dir, which must exist.
func New(dir string, cfg Config) (*Tracker, error) {
	if !prefixShape.MatchString(cfg.Prefix) {
		return nil, fmt.Errorf("file tracker: prefix %q must be letters and digits, starting with a letter", cfg.Prefix)
	}
	if len(cfg.Statuses) == 0 {
		return nil, errors.New("file tracker: no statuses configured")
	}
	for _, s := range cfg.Statuses {
		if !oneLine(s) {
			return nil, fmt.Errorf("file tracker: status %q must be one non-blank line", s)
		}
	}
	for _, d := range cfg.Done {
		if !slices.Contains(cfg.Statuses, d) {
			return nil, fmt.Errorf("file tracker: done status %q is not one of the statuses", d)
		}
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("file tracker: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("file tracker: %s is not a directory", dir)
	}
	return &Tracker{
		dir: dir, cfg: cfg, write: writeAtomic,
		keyFile: regexp.MustCompile(`^` + cfg.Prefix + `-([1-9][0-9]{0,8})\.md$`),
	}, nil
}

func (t *Tracker) path(key string) string { return filepath.Join(t.dir, key+".md") }

// read loads one ticket. A key of the wrong shape is not found rather than
// read, so a key can never name a file outside the directory.
func (t *Tracker) read(key string) (ticket, error) {
	n, ok := t.keyNumber(key + ".md")
	if !ok {
		return ticket{}, fmt.Errorf("ticket %s: %w", key, tracker.ErrNotFound)
	}
	data, err := os.ReadFile(t.path(key))
	if errors.Is(err, os.ErrNotExist) {
		return ticket{}, fmt.Errorf("ticket %s: %w", key, tracker.ErrNotFound)
	}
	if err != nil {
		return ticket{}, fmt.Errorf("ticket %s: %w", key, err)
	}
	tk, err := parse(key, n, data)
	if err != nil {
		return ticket{}, fmt.Errorf("ticket %s: %w", t.path(key), err)
	}
	if tk.status == "" || !t.cfg.AnyStatus && !slices.Contains(t.cfg.Statuses, tk.status) {
		return ticket{}, fmt.Errorf("ticket %s: %w", t.path(key), t.noStatus(tk.status))
	}
	return tk, nil
}

func (t *Tracker) noStatus(name string) error {
	return fmt.Errorf("no status %q (have: %s)", name, strings.Join(t.cfg.Statuses, ", "))
}

func (t *Tracker) checkTeam(team string) error {
	if team != "" && team != t.cfg.Prefix {
		return fmt.Errorf("team %q is not this tracker's %q", team, t.cfg.Prefix)
	}
	return nil
}

func (t *Tracker) toTicket(tk ticket) tracker.Ticket {
	return tracker.Ticket{
		ID: tk.key, Key: tk.key, Title: tk.title, URL: t.path(tk.key),
		Description: tk.description, Priority: tk.priority, Status: tk.status, Project: tk.project, Labels: tk.labels,
		Parent: tk.parent, Unassigned: true, // a ticket file names no people
	}
}

// Get fetches one ticket.
func (t *Tracker) Get(_ context.Context, key string) (tracker.Ticket, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tk, err := t.read(key)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("get: %w", err)
	}
	return t.toTicket(tk), nil
}

// store writes tk, reads it back and fails unless it reads as written.
func (t *Tracker) store(tk ticket) error {
	if err := t.write(t.path(tk.key), tk.format()); err != nil {
		return err
	}
	got, err := t.read(tk.key)
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	if !equal(got, tk) {
		return fmt.Errorf("ticket %s: %w", tk.key, tracker.ErrReadBack)
	}
	return nil
}

func equal(a, b ticket) bool {
	return a.key == b.key && a.title == b.title && a.status == b.status && a.project == b.project && a.parent == b.parent &&
		a.priority == b.priority && a.description == b.description &&
		slices.Equal(a.labels, b.labels) && slices.Equal(a.blockedBy, b.blockedBy) && slices.Equal(a.related, b.related)
}

// MoveTo sets a ticket's status to target, which must be one of the
// configured statuses; any status can be reached from any other.
func (t *Tracker) MoveTo(_ context.Context, key, target string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !slices.Contains(t.cfg.Statuses, target) {
		return fmt.Errorf("move %s: %w", key, t.noStatus(target))
	}
	tk, err := t.read(key)
	if err != nil {
		return fmt.Errorf("move %s to %s: %w", key, target, err)
	}
	if tk.status == target {
		return nil
	}
	tk.status = target
	if err := t.store(tk); err != nil {
		return fmt.Errorf("move %s to %s: %w", key, target, err)
	}
	return nil
}

// Create writes a new ticket under the next free number.
func (t *Tracker) Create(_ context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tk, err := t.newTicket(nt)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("create %q: %w", nt.Title, err)
	}
	if err := t.store(tk); err != nil {
		return tracker.Ticket{}, fmt.Errorf("create %q: %w", nt.Title, err)
	}
	return t.toTicket(tk), nil
}

func (t *Tracker) newTicket(nt tracker.NewTicket) (ticket, error) {
	if err := t.checkTeam(nt.Team); err != nil {
		return ticket{}, err
	}
	if !oneLine(nt.Title) {
		return ticket{}, errors.New("title must be one non-blank line")
	}
	if strings.ContainsAny(nt.Project, "\r\n") {
		return ticket{}, fmt.Errorf("project %q must be one line", nt.Project)
	}
	if strings.ContainsAny(nt.Parent, "\r\n") {
		return ticket{}, fmt.Errorf("parent %q must be one line", nt.Parent)
	}
	status := nt.Status
	if status == "" {
		status = t.cfg.Statuses[0]
	}
	if !slices.Contains(t.cfg.Statuses, status) {
		return ticket{}, t.noStatus(status)
	}
	for _, l := range nt.Labels {
		if strings.TrimSpace(l) != l || l == "" || strings.ContainsAny(l, ",\r\n") {
			return ticket{}, fmt.Errorf("label %q must be one word or phrase without commas", l)
		}
	}
	next, err := t.nextNumber()
	if err != nil {
		return ticket{}, err
	}
	return ticket{
		key: fmt.Sprintf("%s-%d", t.cfg.Prefix, next), title: strings.TrimSpace(nt.Title),
		status: status, project: strings.TrimSpace(nt.Project), parent: strings.TrimSpace(nt.Parent), priority: nt.Priority,
		labels: slices.Clone(nt.Labels), description: nt.Description,
	}, nil
}

// oneLine reports whether s fits on one front matter line. A line break would
// end the field early and start a new one, so "P\nstatus: Done" could set a
// ticket's status through its project.
func oneLine(s string) bool {
	return strings.TrimSpace(s) != "" && !strings.ContainsAny(s, "\r\n")
}

// keyNumber reports whether name is a ticket file, and its ticket number.
func (t *Tracker) keyNumber(name string) (int, bool) {
	m := t.keyFile.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// keys lists the ticket keys in the directory with their numbers.
func (t *Tracker) keys() (map[string]int, error) {
	entries, err := os.ReadDir(t.dir)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", t.dir, err)
	}
	out := map[string]int{}
	for _, e := range entries {
		if n, ok := t.keyNumber(e.Name()); ok && !e.IsDir() {
			out[strings.TrimSuffix(e.Name(), ".md")] = n
		}
	}
	return out, nil
}

func (t *Tracker) nextNumber() (int, error) {
	keys, err := t.keys()
	if err != nil {
		return 0, err
	}
	highest := 0
	for _, n := range keys {
		highest = max(highest, n)
	}
	return highest + 1, nil
}

// FileQuestion creates q's question ticket and links it as blocking q.Blocks.
func (t *Tracker) FileQuestion(ctx context.Context, q tracker.Question) (tracker.Ticket, error) {
	return tracker.FileQuestion(ctx, t, q)
}
