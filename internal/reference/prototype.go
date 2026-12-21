package reference

import "strings"

// Prototype is the commit or ref text pins its prototype to: a repo whose
// name holds "prototype" named as owner/name at a commit or @ref, else
// "prototype" or "prototypes" followed within three words by a commit, as
// requirements write it in prose. Empty when text pins none.
func Prototype(text string) string {
	for _, m := range Named(text) {
		if strings.Contains(strings.ToLower(m.Repo), "prototype") {
			return m.Ref
		}
	}
	return shortNamed(text, "prototype")
}
