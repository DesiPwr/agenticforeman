// Package release keeps afm on tagged releases: it tells a release build from
// a branch build, and installs the newest tag once its CI has passed, so afm
// never runs from a branch it is changing.
package release

import (
	"regexp"
	"strconv"
)

var releasePattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// IsRelease reports whether v is a plain release tag such as v0.1.0. Branch
// builds (pseudo-versions, +dirty, devel) and pre-releases are not.
func IsRelease(v string) bool {
	return releasePattern.MatchString(v)
}

// Newer reports whether release a is newer than b. Any release is newer than
// something that is not one.
func Newer(a, b string) bool {
	pa, okA := parts(a)
	pb, okB := parts(b)
	switch {
	case !okA:
		return false
	case !okB:
		return true
	}
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

// Latest returns the newest release among tags.
func Latest(tags []string) (string, bool) {
	best := ""
	for _, t := range tags {
		if IsRelease(t) && (best == "" || Newer(t, best)) {
			best = t
		}
	}
	return best, best != ""
}

func parts(v string) ([3]int, bool) {
	m := releasePattern.FindStringSubmatch(v)
	if m == nil {
		return [3]int{}, false
	}
	var p [3]int
	for i := range p {
		p[i], _ = strconv.Atoi(m[i+1])
	}
	return p, true
}
