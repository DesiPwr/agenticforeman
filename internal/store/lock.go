package store

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
)

// ErrLocked is returned, wrapped, when another process holds a store's lock.
var ErrLocked = errors.New("store is locked")

// Lock takes the lock on the store at path, held in path+".lock", for one
// process at a time, and writes owner into it so a refused process can say
// who holds it. The operating system frees the lock when its holder ends,
// crash or not, so a stale lock never refuses anyone. The returned unlock
// frees it.
func Lock(path, owner string) (unlock func() error, err error) {
	name := path + ".lock"
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // G304: the operator's own store's lock
	if err != nil {
		return nil, fmt.Errorf("lock store %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		held, _ := os.ReadFile(name) //nolint:gosec // G304: as above
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("store %s is used by %s: %w", path, cmp.Or(strings.TrimSpace(string(held)), "another process"), ErrLocked)
		}
		return nil, fmt.Errorf("lock store %s: %w", path, err)
	}
	if err := f.Truncate(0); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock store %s: %w", path, err)
	}
	if _, err := f.WriteAt([]byte(owner+"\n"), 0); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock store %s: %w", path, err)
	}
	// Closing the file frees the lock. The file itself stays: removing it
	// would let a process that opened it just before take a lock on a file
	// no one else can find.
	return func() error {
		if err := f.Close(); err != nil {
			return fmt.Errorf("unlock store %s: %w", path, err)
		}
		return nil
	}, nil
}
