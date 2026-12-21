package hub

import (
	"path"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// InSurface reports whether a slash-separated path relative to the repo root
// lies inside the surface, by its surface map patterns.
func InSurface(sf store.Surface, p string) bool {
	return slices.ContainsFunc(sf.Paths, func(pattern string) bool { return matchPath(pattern, p) })
}

// matchPath reports whether a slash-separated path relative to the repo root
// is covered by one surface map pattern. A pattern ending in "/" covers the
// whole directory, "**" stands for any number of directories, and every
// other part is matched as path.Match matches one name.
func matchPath(pattern, p string) bool {
	if strings.HasSuffix(pattern, "/") {
		pattern += "**"
	}
	return matchParts(strings.Split(pattern, "/"), strings.Split(p, "/"))
}

func matchParts(pattern, parts []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			for i := 0; i <= len(parts); i++ {
				if matchParts(pattern[1:], parts[i:]) {
					return true
				}
			}
			return false
		}
		if len(parts) == 0 {
			return false
		}
		if ok, _ := path.Match(pattern[0], parts[0]); !ok {
			return false
		}
		pattern, parts = pattern[1:], parts[1:]
	}
	return len(parts) == 0
}
