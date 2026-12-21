package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// OpenURLFunc opens a link in the operator's browser.
type OpenURLFunc func(ctx context.Context, url string) error

// parseUI reads `afm ui`: get a one-time sign-in link from the server and
// open the browser at it. With no browser to open, the link is printed to
// open by hand; it is good once, for two minutes. The browser is signed in
// as $USER, or operator, as afm decide answers.
func (a App) parseUI(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm ui", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	if err := fs.Parse(args); err != nil {
		return nil, errUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(a.Stderr, "afm ui: want no arguments")
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		l, err := c.SignInLink(ctx, api.SignInOptions{By: cmp.Or(a.getenv("USER"), "operator")})
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if a.OpenURL != nil && a.OpenURL(ctx, l.URL) == nil {
			return say(w, "Opened the afm UI in your browser.\n")
		}
		return say(w, "Open this link in your browser; it signs in once, within two minutes:\n%s\n", l.URL)
	}, nil
}
