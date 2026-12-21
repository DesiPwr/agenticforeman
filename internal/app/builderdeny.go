package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// repoDeny is the builder_deny of p's recipe for each of repos that has
// one, by repo as given; nil when none has.
func repoDeny(p pack.Pack, repos []string) map[string][]string {
	var out map[string][]string
	for _, repo := range repos {
		r, ok := p.Recipe(repo)
		if !ok || len(r.BuilderDeny) == 0 {
			continue
		}
		if out == nil {
			out = map[string][]string{}
		}
		out[repo] = r.BuilderDeny
	}
	return out
}

// denyText is what afm plan shows of repos' builder_deny: one line per
// repo whose recipe has any, in the order given; empty when none has.
func denyText(p pack.Pack, repos []string) string {
	deny := repoDeny(p, repos)
	var b strings.Builder
	for _, repo := range repos {
		if d := deny[repo]; len(d) > 0 {
			fmt.Fprintf(&b, "Builders and QA may never run in %s: %s\n", repo, strings.Join(d, ", "))
		}
	}
	return b.String()
}

// runRepos are the repos run r's plan p holds or builds in, the run's own
// first, each once in any case.
func runRepos(r store.Run, p plan.Plan) []string {
	var out []string
	seen := map[string]bool{}
	add := func(repo string) {
		if k := strings.ToLower(strings.TrimSpace(repo)); k != "" && !seen[k] {
			seen[k] = true
			out = append(out, repo)
		}
	}
	add(r.Repo)
	for _, repo := range p.Repos {
		add(repo.GitHubRepo)
	}
	for _, t := range p.Tickets {
		add(t.Repo)
	}
	for _, repo := range slices.Sorted(maps.Keys(p.RepoBases)) {
		add(repo)
	}
	return out
}

// runPack is the pack run r's plan was made to start with, else the
// server's.
func (b *backend) runPack(ctx context.Context, r store.Run) (pack.Pack, error) {
	ps, err := b.st.PlanStart(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) {
		return b.cfg.Pack, nil
	}
	if err != nil {
		return pack.Pack{}, err //nolint:wrapcheck // store errors say what failed
	}
	var o cli.RunOptions
	if err := json.Unmarshal([]byte(ps.Options), &o); err != nil {
		return pack.Pack{}, fmt.Errorf("read run %d's options: %w", r.ID, err)
	}
	return b.packOf(ctx, o.Pack)
}
