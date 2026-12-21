package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
)

// recipeProject is the Compose project a recipe is resolved under when
// checked; nothing is started under it.
const recipeProject = "afm-recipe-check"

// CheckRecipe checks Compose files kept outside a repo, as a pack's recipe
// is, before any ticket runs them: that each exists, that Compose resolves
// them against a placeholder worktree, and that no service uses the host
// network, runs privileged or publishes a fixed host port, which would
// reach the host or collide between tickets. It returns every failure.
func CheckRecipe(ctx context.Context, d Docker, files []string, setupService string) []error {
	var errs []error
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			errs = append(errs, fmt.Errorf("compose file %s: %w", f, err))
		}
	}
	if len(errs) > 0 {
		return errs
	}
	placeholder, err := os.MkdirTemp("", "afm-worktree-")
	if err != nil {
		return []error{fmt.Errorf("make a placeholder worktree: %w", err)}
	}
	defer func() { _ = os.RemoveAll(placeholder) }()
	args := []string{"compose", "-p", recipeProject, "--project-directory", placeholder}
	for _, f := range files {
		args = append(args, "-f", f)
	}
	out, err := runEnv(ctx, d, placeholder, []string{WorktreeVar + "=" + placeholder}, append(args, "config", "--format", "json")...)
	if err != nil {
		return []error{fmt.Errorf("compose config does not resolve: %w", err)}
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		return []error{fmt.Errorf("read compose config: %w", err)}
	}
	return recipeFailures(cfg, setupService)
}

func recipeFailures(cfg map[string]any, setupService string) []error {
	services, _ := cfg["services"].(map[string]any)
	if len(services) == 0 {
		return []error{errors.New("the stack has no services")}
	}
	var errs []error
	if _, ok := services[setupService]; setupService != "" && !ok {
		errs = append(errs, fmt.Errorf("setup service %s is not in the stack", setupService))
	}
	for _, name := range slices.Sorted(maps.Keys(services)) {
		svc, _ := services[name].(map[string]any)
		if mode, _ := svc["network_mode"].(string); mode == "host" {
			errs = append(errs, fmt.Errorf("service %s uses network_mode \"host\", which reaches the host", name))
		}
		if svc["privileged"] == true {
			errs = append(errs, fmt.Errorf("service %s is privileged, which reaches the host", name))
		}
		ports, _ := svc["ports"].([]any)
		for _, p := range ports {
			port, _ := p.(map[string]any)
			if published, _ := port["published"].(string); published != "" {
				errs = append(errs, fmt.Errorf("service %s publishes host port %s, which two tickets cannot share; publish the container port alone", name, published))
			}
		}
	}
	return errs
}
