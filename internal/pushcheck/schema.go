package pushcheck

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// SchemaChange returns the files ticket's branch changes since it left base
// inside the DB-owned surfaces of the ticket's repo, and their diff, for the
// DB agent to review before the push. Another repo's surfaces never cover
// the branch's files. A repo with no DB-owned surface, or a branch that
// changes nothing in one, returns none.
func (c *Checker) SchemaChange(ctx context.Context, ticket, dir, branch string) ([]string, string, error) {
	repo, err := c.st.TicketRepo(ctx, c.runID, ticket)
	if err != nil {
		return nil, "", fmt.Errorf("schema change %s: %w", branch, err)
	}
	surfaces, err := c.st.ListSurfaces(ctx, c.runID)
	if err != nil {
		return nil, "", fmt.Errorf("schema change %s: %w", branch, err)
	}
	surfaces = slices.DeleteFunc(surfaces, func(sf store.Surface) bool { return sf.Owner != hub.RoleDB || sf.Repo != repo })
	if len(surfaces) == 0 {
		return nil, "", nil
	}
	files, err := changedFiles(ctx, dir, c.base, "...", branch)
	if err != nil {
		return nil, "", fmt.Errorf("schema change %s: %w", branch, err)
	}
	files = slices.DeleteFunc(files, func(f string) bool {
		return !slices.ContainsFunc(surfaces, func(sf store.Surface) bool { return hub.InSurface(sf, f) })
	})
	if len(files) == 0 {
		return nil, "", nil
	}
	//nolint:gosec // G204: git diff with revisions changedFiles checked, and paths after "--".
	cmd := exec.CommandContext(ctx, "git", append([]string{"diff", "--no-renames", c.base + "..." + branch, "--"}, files...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		return nil, "", fmt.Errorf("schema change %s: diff: %w", branch, err)
	}
	return files, strings.TrimSpace(string(out)), nil
}
