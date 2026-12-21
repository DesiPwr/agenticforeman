package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/release"
	"github.com/DesiPwr/agenticforeman/internal/servers"
)

// versionTimeout bounds asking an installed afm binary its version.
const versionTimeout = 10 * time.Second

// installer installs a release tag, or with "" the newest one.
type installer interface {
	UpdateTo(ctx context.Context, current, tag string) (release.Outcome, error)
}

// updateDeps are what self-update reads beyond its options: the home
// directory, the clock, the version an installed binary reports, how a
// latest server's release has done, and the installer for the options.
type updateDeps struct {
	home       string
	now        func() time.Time
	binVersion func(ctx context.Context, path string) string
	trial      func(ctx context.Context, s servers.Server) release.Trial
	installer  func(o cli.SelfUpdateOptions) (installer, error)
}

// SelfUpdate installs the newest release whose CI passed, or, with
// --server, the release that server's channel takes into its binary.
func SelfUpdate(ctx context.Context, o cli.SelfUpdateOptions, w io.Writer) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find home directory: %w", err)
	}
	return selfUpdate(ctx, o, w, updateDeps{
		home: home, now: time.Now, binVersion: binVersion, trial: serverTrial,
		installer: func(o cli.SelfUpdateOptions) (installer, error) {
			//nolint:wrapcheck // configuration errors read on their own
			return release.NewUpdater(release.UpdaterConfig{Repo: o.Repo, Remote: o.Remote, GitHubRepo: o.GitHubRepo, InstallPath: o.To, NoUI: o.NoUI})
		},
	})
}

func selfUpdate(ctx context.Context, o cli.SelfUpdateOptions, w io.Writer, d updateDeps) error {
	list, err := servers.Load(servers.Path(d.home), d.home)
	if err != nil {
		return err //nolint:wrapcheck // the error names the file
	}
	if o.Server == "" {
		return updateDefault(ctx, o, w, list, d)
	}
	s, err := list.Find(o.Server)
	if err != nil {
		return err //nolint:wrapcheck // the error lists the known servers
	}
	o.To = s.Binary(d.home)
	current := d.binVersion(ctx, o.To)
	tag := ""
	if s.Proven() {
		if tag, err = release.ProvenRelease(latestTrials(ctx, list, d), d.now()); err != nil {
			return fmt.Errorf("server %s is on the proven channel: %w; nothing installed", s.Name, err)
		}
	}
	u, err := d.installer(o)
	if err != nil {
		return err
	}
	out, err := u.UpdateTo(ctx, current, tag)
	if err != nil {
		return err //nolint:wrapcheck // update errors name the tag and the step
	}
	if s.Proven() && out.Installed {
		if _, err := fmt.Fprintf(w, "afm %s is proven: a latest server has run it for at least %s, with a run finished and none stalled or failed.\n",
			tag, release.ProvenAfter); err != nil {
			return fmt.Errorf("write: %w", err)
		}
	}
	return reportUpdate(w, out)
}

// updateDefault is self-update as it always was: the newest release into
// --to or the default binary. It refuses a binary a proven server runs,
// which would then take the newest release with every latest server.
func updateDefault(ctx context.Context, o cli.SelfUpdateOptions, w io.Writer, list servers.List, d updateDeps) error {
	if o.To == "" {
		o.To = servers.DefaultBin(d.home)
	}
	for _, s := range list {
		if s.Proven() && s.Binary(d.home) == o.To {
			return fmt.Errorf("server %s is on the proven channel and runs %s, so the newest release does not go there: "+
				"update it with afm self-update --server %s, or the latest servers with --server <name>", s.Name, o.To, s.Name)
		}
	}
	u, err := d.installer(o)
	if err != nil {
		return err
	}
	out, err := u.UpdateTo(ctx, o.Current, "")
	if err != nil {
		return err //nolint:wrapcheck // update errors name the tag and the step
	}
	return reportUpdate(w, out)
}

// latestTrials asks each latest server how its release has done.
func latestTrials(ctx context.Context, list servers.List, d updateDeps) []release.Trial {
	var trials []release.Trial
	for _, s := range list {
		if !s.Proven() {
			trials = append(trials, d.trial(ctx, s))
		}
	}
	return trials
}

// serverTrial asks a running server how its release has done.
func serverTrial(ctx context.Context, s servers.Server) release.Trial {
	tr := release.Trial{Server: s.Name}
	info, err := version(ctx, s)
	if err != nil {
		tr.Err = err
		return tr
	}
	tr.Version = info.Version
	if info.Release == nil {
		tr.Err = fmt.Errorf("it runs %s but has recorded no release taken; it records one when afm serve starts", info.Version)
		return tr
	}
	tr.Since, tr.Finished, tr.Failed = info.Release.Since, info.Release.Finished, info.Release.Failed
	return tr
}

// binVersion is the version the afm binary at path reports, "" when there
// is none there or it does not answer.
func binVersion(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output() //nolint:gosec // G204: an afm binary the operator named
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(string(out), "\n")
	v, ok := strings.CutPrefix(strings.TrimSpace(first), "afm ")
	if !ok {
		return ""
	}
	return v
}
