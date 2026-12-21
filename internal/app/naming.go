package app

import (
	"context"

	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/reference"
	"github.com/DesiPwr/agenticforeman/internal/ship"
)

// planNames are where a plan's naming shapes come from besides the repo's
// CLAUDE.md files: the operator's home, whose .claude/CLAUDE.md is read too
// (none when empty), and the pack's templates, which apply where CLAUDE.md
// states no shape.
type planNames struct {
	pack naming.Shapes
	home string
	// refs are the pack's reference repos, copied under refRoot for the
	// architect to read while it plans.
	refs    []reference.Repo
	refRoot string
	// sharedAppend are the pack's files every ticket appends to, which
	// never hold tickets apart.
	sharedAppend []string
	// foundationChain is how long a chain grows before the architect looks
	// for a foundation to split out, 0 for afm's default.
	foundationChain int
	// noPack says the plan is made without a pack, so its project names
	// its local-only checks itself.
	noPack bool
}

// namesFrom is what a plan takes from the pack p and the environment, with
// reference copies kept beside the store at storePath.
func namesFrom(p pack.Pack, getenv func(string) string, storePath string) planNames {
	return planNames{pack: p.Git, home: getenv("HOME"), refs: p.References, refRoot: referenceRoot(storePath), sharedAppend: p.Plan.SharedAppend,
		foundationChain: p.Plan.FoundationChain, noPack: !p.Loaded()}
}

// runShapes are the shapes a run names branches, titles and commits by:
// those its plan was approved with. A plan saved before they were recorded
// keeps the pack's.
func runShapes(approved plan.Plan, packShapes naming.Shapes) naming.Shapes {
	if approved.Naming == nil {
		return packShapes
	}
	return approved.Naming.Shapes()
}

// laneShapes are the shapes each repo of a run names by: those its plan
// was approved with for that repo. A plan saved before they were recorded
// keeps the pack's.
func laneShapes(approved plan.Plan, packShapes naming.Shapes) func(repo string) naming.Shapes {
	return func(repo string) naming.Shapes {
		if approved.Naming == nil {
			return packShapes
		}
		return approved.ShapesFor(repo)
	}
}

// pushChecks runs each check before a push in turn, stopping at the first
// refusal.
func pushChecks(checks ...ship.CheckFunc) ship.CheckFunc {
	return func(ctx context.Context, key, dir, branch string) error {
		for _, c := range checks {
			if err := c(ctx, key, dir, branch); err != nil {
				return err
			}
		}
		return nil
	}
}
