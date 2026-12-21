package app

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/servers"
)

// startWait is how long afm setup waits for a server it started to answer.
const startWait = 30 * time.Second

// StartServer starts afm serve --server name in the background, its output
// in ~/.afm/<name>-serve.log, and returns once it answers. One already up
// is left as it is.
func StartServer(ctx context.Context, name string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find home directory: %w", err)
	}
	list, err := servers.Load(servers.Path(home), home)
	if err != nil {
		return err //nolint:wrapcheck // the error names the file
	}
	s, err := list.Find(name)
	if err != nil {
		return err //nolint:wrapcheck // the error lists the known servers
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find afm: %w", err)
	}
	log := filepath.Join(home, ".afm", name+"-serve.log")
	return startServer(ctx, s.Addr, startCommand(s, exe), log, startWait)
}

// startServer runs command, in a session of its own so it outlives this
// process, unless something already answers at addr, and waits up to wait
// for addr to answer. A command that stops first is an error naming log.
func startServer(ctx context.Context, addr string, command []string, log string, wait time.Duration) error {
	if up(ctx, http.DefaultClient, addr) == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(log), err)
	}
	out, err := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // G304: afm's own log
	if err != nil {
		return fmt.Errorf("open %s: %w", log, err)
	}
	defer func() { _ = out.Close() }()
	// Not tied to ctx: the server keeps running once setup ends.
	cmd := exec.Command(command[0], command[1:]...) //nolint:gosec,noctx // G204: afm itself, or a test's command
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", command[0], err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- cmd.Wait() }()
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-stopped:
			return fmt.Errorf("the server stopped (%w); its output is in %s", err, log)
		case <-deadline.C:
			return fmt.Errorf("the server did not answer at %s within %v; its output is in %s", addr, wait, log)
		case <-ctx.Done():
			return fmt.Errorf("wait for the server: %w", ctx.Err())
		case <-tick.C:
			if up(ctx, http.DefaultClient, addr) == nil {
				return nil
			}
		}
	}
}
