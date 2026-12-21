package cli

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// useUsage is --use's help, the same on afm plan, afm run and afm start.
const useUsage = "a project kept with afm project add, whose folder and options fill in the flags not given " +
	"(default: the project kept for --github-repo, if one is)"

// probeProject stands in for a kept project's name while afm checks
// whether a command line would parse with one.
const probeProject = "\x00kept"

// named are what a parsed command line names: the kept project, the GitHub
// repo and the operator's folder.
type named struct{ project, repo, folder string }

// withKept is the call for args, parsed by parse and made by call. When
// they name a GitHub repo and no kept project, the call first asks the
// server for the project kept for that repo: if one keeps it, args are
// parsed again with --use and it, so its folder and settings fill in the
// flags not given, whatever folder afm runs in, and the call says so. Else
// args parse as they are, failing as they would have.
func withKept[T any](a App, args []string, parse func([]string, io.Writer) (T, error), names func(T) named,
	call func(T) apiCall) (apiCall, error) {
	var plainErr bytes.Buffer
	plain, plainParse := parse(args, &plainErr)
	probe, probeErr := parse(append([]string{"--use", probeProject}, args...), io.Discard)
	if probeErr != nil || names(probe).project != probeProject || names(probe).repo == "" {
		_, _ = a.Stderr.Write(plainErr.Bytes())
		if plainParse != nil {
			return nil, plainParse
		}
		return call(plain), nil
	}
	repo := names(probe).repo
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		p, found, err := keptFor(ctx, c, repo)
		if err != nil {
			return err
		}
		if !found {
			// No project fills in what the flags left out, so they fail
			// as they would have.
			if plainParse != nil {
				_, _ = a.Stderr.Write(plainErr.Bytes())
				return plainParse
			}
			return call(plain)(ctx, c, w)
		}
		o, err := parse(append([]string{"--use", p.Name}, args...), a.Stderr)
		if err != nil {
			return err
		}
		folder := cmp.Or(names(o).folder, p.Options.Repo)
		if err := say(w, "Using project %s, kept for %s: its folder %s and its settings fill in the flags not given.\n", p.Name, repo, folder); err != nil {
			return err
		}
		return call(o)(ctx, c, w)
	}, nil
}

// keptFor is the project kept for GitHub repo repo, owner/name in any
// case. Two keeping it are refused, as afm cannot tell which is meant.
func keptFor(ctx context.Context, c *api.Client, repo string) (api.Project, bool, error) {
	ps, err := c.Projects(ctx)
	if err != nil {
		return api.Project{}, false, err //nolint:wrapcheck // the client's errors name the call
	}
	var out []api.Project
	for _, p := range ps {
		if strings.EqualFold(strings.TrimSpace(p.Options.GitHubRepo), strings.TrimSpace(repo)) {
			out = append(out, p)
		}
	}
	switch len(out) {
	case 0:
		return api.Project{}, false, nil
	case 1:
		return out[0], true, nil
	}
	return api.Project{}, false, fmt.Errorf("projects %s and %s both keep %s; say which with --use", out[0].Name, out[1].Name, repo)
}
