package app

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/release"
	"github.com/DesiPwr/agenticforeman/internal/servers"
	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// afmGitHubRepo is where afm's releases and their CI are, as the README's
// install names it.
const afmGitHubRepo = "DesiPwr/agenticforeman"

// releaseNeeds asks that a proven server be no more than one release behind
// the newest a latest server on the host has: further behind, it is missing
// fixes the latest servers have been running without it.
func releaseNeeds(srv servers.Server, d setupDeps) []setup.Need {
	if !srv.Proven() {
		return nil
	}
	versionOf := d.binVersion
	if versionOf == nil {
		versionOf = binVersion
	}
	return []setup.Need{{
		Name: "Server " + srv.Name + " (proven) within one release of the latest servers",
		Check: func(ctx context.Context, _ setup.Runner) error {
			list, err := servers.Load(servers.Path(d.home), d.home)
			if err != nil {
				return err //nolint:wrapcheck // the error names the file
			}
			mine := versionOf(ctx, srv.Binary(d.home))
			newest, by := "", ""
			for _, s := range list {
				if v := versionOf(ctx, s.Binary(d.home)); !s.Proven() && release.Newer(v, newest) {
					newest, by = v, s.Name
				}
			}
			update := fmt.Sprintf("afm self-update --server %s --github-repo %s", srv.Name, afmGitHubRepo)
			if mine == "" {
				return setup.Hint(fmt.Sprintf("%s has no afm at %s yet. Install a proven release: %s", srv.Name, srv.Binary(d.home), update))
			}
			if n := release.Behind(newest, mine); n > 1 {
				return setup.Hint(fmt.Sprintf("%s runs %s, %d releases behind %s's %s. Update it once a release is proven: %s",
					srv.Name, mine, n, by, newest, update))
			}
			return nil
		},
	}}
}
