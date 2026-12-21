//go:build !unix

package link

import "syscall"

// allowBroadcast does nothing where afm cannot set socket options: a
// worker then asks only the hosts its conductor was last known at.
func allowBroadcast(_, _ string, _ syscall.RawConn) error { return nil }
