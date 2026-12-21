//go:build !unix

package capacity

import "context"

// lockFile takes no lock where flock is not had: afm's servers there do
// not share a machine's checks safely, as afm runs on macOS and Linux.
func lockFile(context.Context, string) (func(), error) { return func() {}, nil }

// alive cannot ask about a process here; every entry counts as running.
func alive(pid int) bool { return pid > 0 }
