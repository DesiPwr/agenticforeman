package app

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/webui"
)

// serverConfig is the API server's configuration: its token and log, the
// embedded web app (nil in a build without it), and the name and version
// the UI shows. The name defaults to the machine's host name.
func serverConfig(o cli.ServeOptions, token string, log *slog.Logger, hostname string) api.ServerConfig {
	return api.ServerConfig{
		Token:   token,
		Log:     log,
		UI:      webui.Files(),
		Name:    cmp.Or(o.Name, hostname),
		Version: o.Version,
		Server:  o.Server,
	}
}

// hostname is the machine's name, or "afm" when it has none to give.
func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "afm"
	}
	return h
}

// OpenBrowser opens url in the operator's default browser.
func OpenBrowser(ctx context.Context, url string) error {
	return openWith(ctx, browserCommand(runtime.GOOS, url))
}

// browserCommand is the command that opens url on goos.
func browserCommand(goos, url string) []string {
	switch goos {
	case "darwin":
		return []string{"open", url}
	case "windows":
		return []string{"rundll32", "url.dll,FileProtocolHandler", url}
	}
	return []string{"xdg-open", url}
}

func openWith(ctx context.Context, argv []string) error {
	//nolint:gosec // G204: the platform's own opener, with a link afm made
	if out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput(); err != nil {
		return fmt.Errorf("open browser with %s: %w: %s", argv[0], err, out)
	}
	return nil
}
