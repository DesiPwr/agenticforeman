package reference

import "testing"

// An epic's requirements pin its prototype by commit, in prose or as
// owner/name at a commit; the Setup screen shows it.
func TestPrototypeIsTheCommitTheTextPins(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ text, want string }{
		{"Build to the prototype at commit ff0a78ee, screens 3 to 5.", "ff0a78ee"},
		{"Design follows the prototypes repo at 1234abcd.", "1234abcd"},
		{"See acme/app-prototypes at 9f8e7d6c for the screens.", "9f8e7d6c"},
		{"See acme/app-prototypes@v2.1 for the screens.", "v2.1"},
		{"The parser comes from acme/gadgets at 1234567.", ""},
		{"No prototype is pinned yet.", ""},
	} {
		if got := Prototype(c.text); got != c.want {
			t.Errorf("Prototype(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}
