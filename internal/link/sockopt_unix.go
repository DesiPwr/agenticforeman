//go:build unix

package link

import "syscall"

// allowBroadcast lets a UDP socket send to a broadcast address, so a
// worker can ask every machine on its local network for the conductor.
func allowBroadcast(_, _ string, c syscall.RawConn) error {
	var serr error
	err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
	})
	if err != nil {
		return err //nolint:wrapcheck // the caller wraps
	}
	return serr //nolint:wrapcheck // the caller wraps
}
