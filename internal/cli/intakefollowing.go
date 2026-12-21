package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// parseIntakeFollow reads `afm intake follow <path> --epic <key> --repo
// <dir> [--name <n>]`. The paths are made absolute here, since the server
// reads the document itself, every interval, from where it lies.
func (a App) parseIntakeFollow(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm intake follow", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.Usage = func() { fmt.Fprintln(a.Stderr, intakeUsage); fs.PrintDefaults() }
	var r api.FollowRequest
	fs.StringVar(&r.Epic, "epic", "", "the epic the document is for (required)")
	fs.StringVar(&r.Repo, "repo", "", "the target repo review reads, as afm intake draft takes it (required)")
	fs.StringVar(&r.Name, "name", "", "the document's name in clause ids (default: from the file name)")
	if err := fs.Parse(interspersed(args)); err != nil {
		return nil, errUsage
	}
	if fs.NArg() != 1 || r.Epic == "" || r.Repo == "" {
		fs.Usage()
		return nil, errUsage
	}
	var err error
	if r.Path, err = filepath.Abs(fs.Arg(0)); err != nil {
		return nil, fmt.Errorf("find the document: %w", err)
	}
	if r.Repo, err = filepath.Abs(r.Repo); err != nil {
		return nil, fmt.Errorf("find the repo: %w", err)
	}
	r.By = a.getenv("USER")
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		f, err := c.Follow(ctx, r)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return writeFollowed(w, f)
	}, nil
}

// writeFollowed says what following a document found on its first read.
func writeFollowed(w io.Writer, f api.Followed) error {
	lines := []string{fmt.Sprintf("Following %s for %s in %s.", f.Name, f.Epic, f.Path)}
	if f.Latest != "" {
		lines = append(lines, fmt.Sprintf("v%s is the latest taken in (intake %d).", f.Latest, f.LatestIntake))
	}
	if text := followState(f); text != "" {
		lines = append(lines, text)
	}
	lines = append(lines, "afm serve reads it at its interval; see how with afm intake following.")
	return say(w, "%s\n", strings.Join(lines, "\n"))
}

func (a App) parseIntakeFollowing(args []string) (apiCall, error) {
	if len(args) != 0 {
		fmt.Fprintln(a.Stderr, intakeUsage)
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		fs, err := c.Following(ctx)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if len(fs) == 0 {
			return say(w, "No documents followed yet.\n")
		}
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tEPIC\tLATEST\tLAST READ\tSTATE\tPATH")
		for _, f := range fs {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", f.Name, f.Epic, orDash(f.Latest), when(f.ReadAt), orDash(followState(f)), f.Path)
		}
		if err := tw.Flush(); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		return nil
	}, nil
}

// followState is what is wrong with a followed document, if anything: its
// last read failed, or its text changed without a new version.
func followState(f api.Followed) string {
	switch {
	case f.Error != "":
		return fmt.Sprintf("read failed at %s: %s", when(f.CheckedAt), f.Error)
	case f.Unversioned != "":
		return fmt.Sprintf("changed without a new version (still says v%s); not taken in", f.Unversioned)
	}
	return ""
}

func when(t *time.Time) string {
	if t == nil {
		return "never"
	}
	return t.Local().Format(time.DateTime)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
