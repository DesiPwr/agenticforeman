package scheduler

import (
	"context"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/reference"
)

// references are the read-only copies of the pack's reference repos the
// ticket's builder and QA read, each at the ref the ticket names, else its
// pin. They are made once per build. A repo the ticket names that the pack
// does not list was put to a person when the run was planned, so it is not
// the builder's to chase.
func (j *job) references(ctx context.Context) ([]reference.Checked, error) {
	if j.refsMade {
		return j.refs, nil
	}
	cfg := j.s.cfg
	if len(cfg.References) == 0 || cfg.ReferenceRoot == "" {
		j.refsMade = true
		return nil, nil
	}
	wants, _ := reference.For(j.t.Title+"\n"+j.t.Description, cfg.References)
	var out []reference.Checked
	for _, w := range wants {
		c, err := reference.Checkout(ctx, cfg.ReferenceRoot, w)
		if err != nil {
			return nil, fmt.Errorf("copy reference repos: %w", err)
		}
		out = append(out, c)
	}
	j.refs, j.refsMade = out, true
	return out, nil
}

// freshReferences are the ticket's reference copies made again, so QA
// reads a branch or HEAD as the remote has it now, with every merge since
// the builder started, such as a producer's in another repo. A
// resumed builder then reads the same copies.
func (j *job) freshReferences(ctx context.Context) ([]reference.Checked, error) {
	j.refsMade = false
	return j.references(ctx)
}

// builderArgs are the builder's flags with read access to the ticket's
// reference copies. A job made fresh to resume the builder (a CI fix,
// requested changes, a rework) has not made them yet, so they are made
// here; each is kept on disk by commit, so this only finds it again. One
// that cannot be made is logged and left out rather than failing the turn,
// as the builder already built from it.
func (j *job) builderArgs(ctx context.Context) []string {
	refs, err := j.references(ctx)
	if err != nil {
		j.s.log.Warn("reference repos for a resumed builder", "ticket", j.t.Key, "err", err)
	}
	// Each repo's builders have their own lane's flags, such as the
	// commands its pack recipe refuses.
	args := j.lane().BuilderArgs
	if len(refs) == 0 {
		return args
	}
	return slices.Concat(args, reference.AddDirs(refs))
}

// referenceDirs are the directories of the ticket's reference copies.
func referenceDirs(cs []reference.Checked) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Dir)
	}
	return out
}
