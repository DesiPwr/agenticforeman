// Package codeowners reads a GitHub CODEOWNERS file and says who owns a
// set of files, as GitHub does: for each file the last rule that matches
// it wins, and a rule with no owners leaves the file unowned.
package codeowners

import (
	"regexp"
	"slices"
	"strings"
)

// Rules are a CODEOWNERS file's rules, in file order.
type Rules []rule

type rule struct {
	match  *regexp.Regexp
	owners []string
}

// Parse reads a CODEOWNERS file. Blank lines, comments and patterns that
// do not compile are skipped, so one bad line costs only itself.
func Parse(text string) Rules {
	var out Rules
	for line := range strings.SplitSeq(text, "\n") {
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		re, err := regexp.Compile(pattern(fields[0]))
		if err != nil {
			continue
		}
		out = append(out, rule{match: re, owners: fields[1:]})
	}
	return out
}

// pattern turns a CODEOWNERS pattern into a regular expression over a
// file's path. A pattern with a slash before its end is anchored at the
// repo's root; one without matches at any depth. A pattern matches a path
// or anything under it.
func pattern(p string) string {
	dir := strings.HasSuffix(p, "/")
	p = strings.TrimSuffix(p, "/")
	anchored := strings.HasPrefix(p, "/") || strings.Contains(p, "/")
	p = strings.TrimPrefix(p, "/")
	var b strings.Builder
	b.WriteString("^")
	if !anchored {
		b.WriteString("(.*/)?")
	}
	for i := 0; i < len(p); i++ {
		switch {
		case strings.HasPrefix(p[i:], "**/"):
			b.WriteString("(.*/)?")
			i += 2
		case strings.HasPrefix(p[i:], "**"):
			b.WriteString(".*")
			i++
		case p[i] == '*':
			b.WriteString("[^/]*")
		case p[i] == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(p[i : i+1]))
		}
	}
	if dir {
		b.WriteString("/.*$")
	} else {
		b.WriteString("(/.*)?$")
	}
	return b.String()
}

// Owners are the owners of files, each once, in the order first met.
func (rs Rules) Owners(files []string) []string {
	var out []string
	for _, f := range files {
		for _, r := range slices.Backward(rs) {
			if !r.match.MatchString(f) {
				continue
			}
			for _, o := range r.owners {
				if !slices.Contains(out, o) {
					out = append(out, o)
				}
			}
			break
		}
	}
	return out
}

// Split sorts owners into the GitHub logins and team slugs a review can be
// requested of, each once. An owner is "@login" or "@org/team", the "@"
// optional; an email address cannot be asked and is left out.
func Split(owners []string) (users, teams []string) {
	for _, o := range owners {
		if strings.Contains(o, "@") && !strings.HasPrefix(o, "@") {
			continue
		}
		o = strings.TrimPrefix(o, "@")
		if o == "" {
			continue
		}
		if _, team, ok := strings.Cut(o, "/"); ok {
			if team != "" && !slices.Contains(teams, team) {
				teams = append(teams, team)
			}
			continue
		}
		if !slices.Contains(users, o) {
			users = append(users, o)
		}
	}
	return users, teams
}
