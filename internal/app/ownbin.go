package app

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"github.com/DesiPwr/agenticforeman/internal/servers"
)

// handOffEnv marks an afm serve started by another afm handing the server
// to its own binary, so the second never hands off again.
const handOffEnv = "AFM_SERVE_HANDED_OFF"

// ownBinary is the binary afm serve --server name must run as: the
// server's bin when it names one and exe, this process's binary, is not
// it; "" when this process is the one to serve. A bin that is not there is
// an error saying how to install it.
func ownBinary(name, home, exe string, getenv func(string) string) (string, error) {
	if name == "" || getenv(handOffEnv) != "" {
		return "", nil
	}
	list, err := servers.Load(servers.Path(home), home)
	if err != nil {
		return "", err //nolint:wrapcheck // the error names the file
	}
	s, err := list.Find(name)
	if err != nil {
		return "", err //nolint:wrapcheck // the error lists the known servers
	}
	if s.Bin == "" {
		return "", nil
	}
	want, err := os.Stat(s.Bin)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("server %s runs %s, which is not there yet: install it with afm self-update --server %s", name, s.Bin, name)
	}
	if err != nil {
		return "", fmt.Errorf("server %s: %w", name, err)
	}
	if self, err := os.Stat(exe); err == nil && os.SameFile(self, want) {
		return "", nil
	}
	return s.Bin, nil
}

// handOff replaces this process with afm serve from bin, on the same
// arguments and environment, so the server runs its own release.
func handOff(bin string) error {
	args := append([]string{bin}, os.Args[1:]...)
	env := append(os.Environ(), handOffEnv+"=1")
	//nolint:gosec // G204: the server's own afm binary from the operator's servers.toml.
	if err := syscall.Exec(bin, args, env); err != nil {
		return fmt.Errorf("run the server's own afm %s: %w", bin, err)
	}
	return nil
}

// startCommand is the command that starts server s in the background: its
// own binary when it names one, else exe.
func startCommand(s servers.Server, exe string) []string {
	bin := exe
	if s.Bin != "" {
		bin = s.Bin
	}
	return []string{bin, "serve", "--server", s.Name}
}
