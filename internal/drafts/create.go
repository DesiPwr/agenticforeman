package drafts

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Tracker is what creation needs from a tracker adapter.
type Tracker interface {
	Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error)
	Link(ctx context.Context, from, to string, kind tracker.LinkKind) error
	Get(ctx context.Context, key string) (tracker.Ticket, error)
}

// Target is where tickets are created: the team, the epic's project, and
// the status planning reads them from, so afm plan --project finds them.
// Parent, when set, is the ticket they are created under.
type Target struct {
	Team    string
	Project string
	Status  string
	Labels  []string
	Parent  string
}

var trackerKey = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[0-9]+$`)

// Create creates every approved draft not yet in the tracker, dependencies
// first, links each to what it depends on, and reads it back. A ticket the
// read-back cannot find criteria or clauses on is held with the problem,
// for a person. It refuses, creating nothing, while any draft waits for
// approval. It returns the drafts as they now are, even on an error, so
// what was created is kept and a retry carries on from there.
func Create(ctx context.Context, tr Tracker, t Target, ds []Draft) ([]Draft, error) {
	out := slices.Clone(ds)
	order, err := plan(t, out)
	if err != nil {
		return out, err
	}
	for _, i := range order {
		if err := create(ctx, tr, t, out, i); err != nil {
			return out, err
		}
	}
	return out, nil
}

// Ready is nil when ds may be created in t as they stand, else the error
// Create would refuse them with, before it calls the tracker.
func Ready(t Target, ds []Draft) error {
	_, err := plan(t, ds)
	return err
}

// plan checks ds may be created and returns the indexes to create, each
// after the drafts it depends on.
func plan(t Target, ds []Draft) ([]int, error) {
	if strings.TrimSpace(t.Project) == "" {
		return nil, errors.New("create tickets: no project to create them in")
	}
	if u := Undecided(ds); len(u) > 0 {
		return nil, fmt.Errorf("create tickets: %w: %s; approve, edit or drop each", ErrUndecided, strings.Join(u, ", "))
	}
	at := make(map[string]int, len(ds))
	for i, d := range ds {
		at[d.ID] = i
	}
	live := 0
	for _, d := range ds {
		if d.State == StateDropped {
			continue
		}
		live++
		for _, dep := range d.DependsOn {
			j, ok := at[dep]
			switch {
			case !ok && !trackerKey.MatchString(dep):
				return nil, fmt.Errorf("create tickets: %w: %s depends on %s, which is no draft and no ticket key", ErrNotReady, d.ID, dep)
			case ok && ds[j].State == StateDropped:
				return nil, fmt.Errorf("create tickets: %w: %s depends on %s, which was dropped; edit %s with --not-depends-on %s, or drop it", ErrNotReady, d.ID, dep, d.ID, dep)
			}
		}
	}
	if live == 0 {
		return nil, fmt.Errorf("create tickets: %w: no draft is approved", ErrNotReady)
	}
	return order(ds, at)
}

// order sorts the approved drafts so each comes after the drafts it
// depends on, keeping their order otherwise; a cycle is an error.
func order(ds []Draft, at map[string]int) ([]int, error) {
	s := sorter{ds: ds, at: at, mark: make([]int, len(ds))}
	for i := range ds {
		if ds[i].State == StateDropped {
			continue
		}
		if err := s.visit(i, nil); err != nil {
			return nil, err
		}
	}
	return s.out, nil
}

// Marks a sorter puts on a draft it has reached; zero is not reached yet.
const (
	visiting = iota + 1 // its dependencies are being sorted
	sorted
)

// sorter puts drafts after their dependencies, depth first.
type sorter struct {
	ds   []Draft
	at   map[string]int
	mark []int
	out  []int
}

func (s *sorter) visit(i int, path []string) error {
	path = append(path, s.ds[i].ID)
	switch s.mark[i] {
	case sorted:
		return nil
	case visiting:
		return fmt.Errorf("create tickets: %w: a cycle of dependencies: %s", ErrNotReady, strings.Join(path, " -> "))
	}
	s.mark[i] = visiting
	for _, dep := range s.ds[i].DependsOn {
		j, ok := s.at[dep]
		if !ok {
			continue
		}
		if err := s.visit(j, path); err != nil {
			return err
		}
	}
	s.mark[i] = sorted
	if s.ds[i].State == StateApproved {
		s.out = append(s.out, i)
	}
	return nil
}

// create puts ds[i] in the tracker, unless an earlier try already did,
// links it and reads it back.
func create(ctx context.Context, tr Tracker, t Target, ds []Draft, i int) error {
	d := &ds[i]
	if d.Ticket == "" {
		tk, err := tr.Create(ctx, tracker.NewTicket{
			Team: t.Team, Project: t.Project, Status: t.Status, Title: d.Summary, Labels: t.Labels, Parent: t.Parent,
			Description: body(*d, func(dep string) string { return keyOf(ds, dep) }),
		})
		if err != nil {
			return fmt.Errorf("create %s: %w", d.ID, err)
		}
		d.Ticket, d.URL = tk.Key, tk.URL
	}
	for _, dep := range d.DependsOn {
		from := keyOf(ds, dep)
		if err := tr.Link(ctx, from, d.Ticket, tracker.LinkBlocks); err != nil {
			return fmt.Errorf("link %s (%s) after %s: %w", d.ID, d.Ticket, from, err)
		}
	}
	got, err := tr.Get(ctx, d.Ticket)
	if err != nil {
		return fmt.Errorf("read back %s (%s): %w", d.ID, d.Ticket, err)
	}
	d.State, d.Problem = StateCreated, readBack(*d, got.Description)
	if d.Problem != "" {
		d.State = StateHeld
	}
	return nil
}

// keyOf is the tracker key a dependency names: its draft's ticket, or the
// key itself.
func keyOf(ds []Draft, dep string) string {
	for _, d := range ds {
		if d.ID == dep {
			return d.Ticket
		}
	}
	return dep
}

// readBack says what the tracker lost from d's ticket, or "" when its
// criteria and every clause id can be found.
func readBack(d Draft, desc string) string {
	if !tracker.HasCriteria(desc) {
		return fmt.Sprintf("%s was created but the tracker shows no acceptance criteria on it; add them under an \"Acceptance criteria\" heading", d.Ticket)
	}
	got := ClauseIDs(desc)
	var lost []string
	for _, c := range d.Clauses {
		if !slices.Contains(got, c) {
			lost = append(lost, c)
		}
	}
	if len(lost) > 0 {
		return fmt.Sprintf("%s was created but the tracker does not show its clause ids %s", d.Ticket, strings.Join(lost, ", "))
	}
	return ""
}

const requirementsHeading = "## Requirements"

// Body is the ticket description for d: its repo and size, its own
// description as drafting wrote it, what it depends on with why, its
// criteria under the heading planning finds them by, and the clause ids it
// carries. Dependencies are named as d names them.
func Body(d Draft) string {
	return body(d, func(dep string) string { return dep })
}

// body is Body with each dependency named by name, such as its tracker key.
func body(d Draft, name func(dep string) string) string {
	var b strings.Builder
	if d.Repo != "" {
		fmt.Fprintf(&b, "Repo: %s\n", d.Repo)
	}
	if d.Size != "" {
		fmt.Fprintf(&b, "Size: %s\n", d.Size)
	}
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	if desc := strings.TrimSpace(d.Description); desc != "" {
		b.WriteString(desc + "\n\n")
	}
	writeDependsOn(&b, d, name)
	b.WriteString("## Acceptance criteria\n\n")
	for _, c := range d.Criteria {
		fmt.Fprintf(&b, "* %s\n", c)
	}
	b.WriteString("\n" + requirementsHeading + "\n\n")
	for _, c := range d.Clauses {
		fmt.Fprintf(&b, "* %s\n", c)
	}
	return b.String()
}

// writeDependsOn lists what d depends on when drafting gave a reason for
// any of it; the tracker's own links already show bare dependencies.
func writeDependsOn(b *strings.Builder, d Draft, name func(dep string) string) {
	if len(d.Reasons) == 0 {
		return
	}
	b.WriteString("## Depends on\n\n")
	for _, dep := range d.DependsOn {
		if r := d.Reasons[dep]; r != "" {
			fmt.Fprintf(b, "* %s: %s\n", name(dep), r)
			continue
		}
		fmt.Fprintf(b, "* %s\n", name(dep))
	}
	b.WriteString("\n")
}

var (
	headingLine = regexp.MustCompile(`^#{1,6}\s`)
	itemLine    = regexp.MustCompile(`^\s*[-*+]\s+(\S+)\s*$`)
)

// ClauseIDs reads the clause ids listed under a description's Requirements
// headings, as Body writes them. Every such section is read, so one a
// drafting skill wrote in its own description cannot hide afm's.
func ClauseIDs(desc string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n") {
		switch {
		case strings.EqualFold(strings.TrimSpace(line), requirementsHeading):
			in = true
		case headingLine.MatchString(line):
			in = false
		case in:
			if m := itemLine.FindStringSubmatch(line); m != nil {
				out = append(out, m[1])
			}
		}
	}
	return out
}
