package scheduler

import (
	"errors"
	"fmt"
	"strings"
)

// Lane is one repo's pieces in a run: where its tickets' worktrees go, the
// checks its review gate runs, and how its branches are merged with its
// base, shipped, checked by CI and reviewed. Bases, CI, Reviews, Commits,
// Schema and Pushes are optional, as in Deps.
type Lane struct {
	Sandboxes Sandboxes
	Gate      Gate
	Bases     Bases
	Shipper   Shipper
	CI        CI
	Reviews   Reviews
	PRFiles   PRFiles
	Commits   Commits
	Schema    Schema
	Pushes    Pushes
	Base      string // what its branches are compared with, such as origin/main
	// Packages answers what its Go tests reach, from its clone; without it
	// no failure counts as outside the change.
	Packages GoPackages
	// CommitShape is its commit subject shape, told to its builders, as
	// Config.CommitShape.
	CommitShape string
	// BuilderArgs are its builders' flags, as Config.BuilderArgs, such as
	// its own repo's refused commands; empty takes Config.BuilderArgs.
	BuilderArgs []string
}

// checkLanes refuses a lane missing a piece every ticket needs.
func checkLanes(lanes map[string]Lane) error {
	for name, l := range lanes {
		switch {
		case laneName(name) == "":
			return errors.New("scheduler: a lane needs its repo's name")
		case l.Sandboxes == nil || l.Gate == nil || l.Shipper == nil:
			return fmt.Errorf("scheduler: lane %s needs its sandboxes, review gate and shipper", name)
		case l.Base == "":
			return fmt.Errorf("scheduler: lane %s needs a base", name)
		}
	}
	return nil
}

// lane is the lane of the ticket's repo: its own, when the run has one for
// it, else the run's, which is the pieces in Deps and Config.Base. Read on
// each call, so a one-repo run uses exactly the pieces it was given.
func (s *Scheduler) lane(key string) Lane {
	return s.laneNamed(s.laneOf(key))
}

// laneOf is the name of the ticket's lane, empty for the run's own.
func (s *Scheduler) laneOf(key string) string {
	repo := laneName(s.repoOf(key))
	for name := range s.d.Lanes {
		if repo != "" && laneName(name) == repo {
			return repo
		}
	}
	return ""
}

// laneNamed is the lane laneOf named.
func (s *Scheduler) laneNamed(name string) Lane {
	for n, l := range s.d.Lanes {
		if name != "" && laneName(n) == name {
			if len(l.BuilderArgs) == 0 {
				l.BuilderArgs = s.cfg.BuilderArgs
			}
			return l
		}
	}
	return s.mainLane()
}

// mainLane is the run's own repo's lane.
func (s *Scheduler) mainLane() Lane {
	return Lane{Sandboxes: s.d.Sandboxes, Gate: s.d.Gate, Bases: s.d.Bases, Shipper: s.d.Shipper, CI: s.d.CI, Reviews: s.d.Reviews, PRFiles: s.d.PRFiles,
		Commits: s.d.Commits, Schema: s.d.Schema, Pushes: s.d.Pushes, Base: s.cfg.Base, CommitShape: s.cfg.CommitShape,
		Packages: s.d.Packages, BuilderArgs: s.cfg.BuilderArgs}
}

// lane is the job's ticket's lane.
func (j *job) lane() Lane { return j.s.lane(j.t.Key) }

// laneName is the name a lane is kept under: the repo's owner/name in lower
// case, as GitHub matches names in any case.
func laneName(repo string) string { return strings.ToLower(strings.TrimSpace(repo)) }
