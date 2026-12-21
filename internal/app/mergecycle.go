package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
)

// cycles is what turnIn knows of a merge line's contract cycles: tickets
// that each use a contract the other writes, so neither could ever merge
// after the other. One whose CI passed on a head holding its
// base's tip cannot depend on code the other has not merged, so it may go
// first; of several, the one earlier in build order. moving are the line's
// tickets moving toward merge read so far, in line order, and green each
// pull request's CI on the current base, as read once. gone are those
// whose pull request GitHub merged or closed before afm recorded it. out
// is why each ticket read so far stepped out of the line, "" for one that
// did not, and holds the open decisions stepOut reads.
type cycles struct {
	b         *backend
	line      []openPR
	producers merge.Producers
	moving    []string
	gone      []string
	green     map[string]string
	out       map[string]string
	holds     map[string]int64
	prs       map[string]linePR
	read      map[string]github.Pull
}

// producerPR reads producer key's pull request from GitHub, once per line
// read, and says where it stands, as "#12 open on GitHub"; merged is
// whether GitHub merged it, so nothing waits on it however afm recorded
// it. One afm opened none for, or that cannot be read, is not
// merged, and says so.
func (c *cycles) producerPR(ctx context.Context, key string) (state string, merged bool) {
	ref, ok := c.prs[key]
	if !ok {
		return "no pull request yet", false
	}
	p, ok := c.read[key]
	if !ok {
		prs, err := c.b.cfg.PRs(ref.repo)
		if err == nil {
			p, err = prs.Pull(ctx, ref.pr)
		}
		if err != nil {
			c.b.cfg.Log.Warn("read a producer's pull request in the merge line", "ticket", key, "pr", ref.pr, "err", err)
			return fmt.Sprintf("#%d, which GitHub could not be read for", ref.pr), false
		}
		c.read[key] = p
	}
	return fmt.Sprintf("#%d %s on GitHub", ref.pr, cmp.Or(strings.ToLower(string(p.State)), "unknown")), p.State == github.Merged
}

// lineProducers are the producers of each ticket of line among line's
// tickets: those not merged yet, which a cycle can run through.
func lineProducers(line []openPR) merge.Producers {
	return func(key string) []merge.Producer {
		i := slices.IndexFunc(line, func(o openPR) bool { return o.ticket.Key == key })
		if i < 0 {
			return nil
		}
		return slices.DeleteFunc(producers(line[i]), func(p merge.Producer) bool {
			return !slices.ContainsFunc(line, func(o openPR) bool { return o.ticket.Key == p.Key })
		})
	}
}

// producerWait is the first ticket o must merge after that afm has not
// recorded merged, as "<ticket>, which <why>: it merges after it"; "" when
// none. A producer none of afm's runs built is left to afm merge, which
// asks the tracker, and one GitHub merged before afm recorded it is not
// waited for either, nor is one whose pull request was open when o joined
// the run, if it closed unmerged since. A producer of a contract cycle
// with o is waited for only while o may not go first; cycle then says why
// o goes first.
func (c *cycles) producerWait(ctx context.Context, o openPR, newest map[string]string) (wait, cycle string) {
	for _, p := range producers(o) {
		if newest[p.Key] == scheduler.StateDropped {
			c.b.releaseDropped(o, p)
			continue
		}
		if !c.waitsFor(p, newest) || c.addsBeside(ctx, o, p) {
			continue
		}
		if p.Surface == "" || !merge.ContractCycle(c.producers, o.ticket.Key, p.Key) {
			pr, merged := c.producerPR(ctx, p.Key)
			if merged {
				continue
			}
			return fmt.Sprintf("%s (%s), which %s: it merges after it", p.Key, pr, producerWhy(p)), ""
		}
		w, first := c.cycleWait(ctx, o, p)
		if w != "" {
			return w, ""
		}
		cycle = cmp.Or(cycle, first)
	}
	return "", cycle
}

// cycleWait is what o waits on of p, a producer of a contract cycle with
// it, as producerWait says it; when it does not wait, first says why o
// goes first.
func (c *cycles) cycleWait(ctx context.Context, o openPR, p merge.Producer) (wait, first string) {
	if k := c.earlierGreen(ctx, o); k != "" {
		return fmt.Sprintf("%s: they use each other's contracts, and %s merges first: "+
			"%s and it is earlier in build order", k, k, c.green[k]), ""
	}
	if c.isGreen(ctx, o) {
		return "", fmt.Sprintf("it and %s use each other's contracts; %s, "+
			"so it cannot depend on %s's unmerged code and merges first", p.Key, c.green[o.ticket.Key], p.Key)
	}
	if i := slices.IndexFunc(c.line, func(x openPR) bool { return x.ticket.Key == p.Key }); i >= 0 && c.isGreen(ctx, c.line[i]) {
		// p is later in line but green while o is not: p goes first, so o
		// says it waits on p rather than on whichever goes green.
		return fmt.Sprintf("%s: they use each other's contracts, and %s merges first: %s", p.Key, p.Key, c.green[p.Key]), ""
	}
	if c.steppedOut(ctx, p.Key) {
		// Waiting to go green on the base would hold o until the other is
		// back: o goes next, so it is brought up to date, and merges once
		// its CI passes there.
		return "", fmt.Sprintf("it and %s use each other's contracts, and %s stepped out of the merge line, "+
			"so it merges first once its CI passes on the current base", p.Key, p.Key)
	}
	return fmt.Sprintf("%s, which %s: they use each other's contracts, "+
		"so the first of them whose CI passes on the current base merges first", p.Key, producerWhy(p)), ""
}

// steppedOut is whether the line's ticket key stepped out of it, not
// moving toward merge, so a partner of its contract cycle goes first.
func (c *cycles) steppedOut(ctx context.Context, key string) bool {
	if why, ok := c.out[key]; ok {
		return why != ""
	}
	i := slices.IndexFunc(c.line, func(o openPR) bool { return o.ticket.Key == key })
	if i < 0 {
		return false
	}
	st := c.b.stepOut(ctx, c.line[i], c.holds)
	why := st.why
	if st.gone {
		why = ""
	}
	c.out[key] = why
	return why != ""
}

// addsBeside is whether o only adds to the surface producer p writes, so
// it does not wait on p's contract; a producer not in the line
// is left to afm merge.
func (c *cycles) addsBeside(ctx context.Context, o openPR, p merge.Producer) bool {
	i := slices.IndexFunc(c.line, func(x openPR) bool { return x.ticket.Key == p.Key })
	return p.Surface != "" && i >= 0 && c.b.addsBeside(ctx, o, c.line[i], p.Surface)
}

// inCycle is whether o and the line's ticket key use each other's
// contracts.
func (c *cycles) inCycle(o openPR, key string) bool {
	return merge.ContractCycle(c.producers, o.ticket.Key, key)
}

// waitsFor reports whether producer p is still to merge: one of afm's,
// neither recorded merged nor gone from GitHub, and not one open when its
// consumer joined the run that closed unmerged since.
func (c *cycles) waitsFor(p merge.Producer, newest map[string]string) bool {
	st, ours := newest[p.Key]
	if !ours || st == scheduler.StateDone || slices.Contains(c.gone, p.Key) {
		return false
	}
	return p.OpenWhenJoined == "" || st != scheduler.StateClosed
}

// releaseDropped logs, once per pair, that o no longer waits on producer p,
// dropped from its run: it will never write what o waited on, and o keeps
// the contract's frozen version as its base.
func (b *backend) releaseDropped(o openPR, p merge.Producer) {
	if _, told := b.dropTold.LoadOrStore(o.ticket.Key+">"+p.Key, true); told {
		return
	}
	b.cfg.Log.Info("the merge line no longer waits on a dropped ticket", "repo", o.repo(), "ticket", o.ticket.Key,
		"dropped", p.Key, "why", "it "+producerWhy(p)+" and was dropped from its run, so it will never merge")
}

// producerWhy is why a ticket merges after producer p, as the line says it.
func producerWhy(p merge.Producer) string {
	switch {
	case p.Surface != "":
		return "writes the " + p.Surface + " contract it uses"
	case p.OpenWhenJoined != "":
		return "had its pull request open when it joined the run, and uses the " + p.OpenWhenJoined + " contract it writes"
	}
	return "blocks it"
}

// earlierGreen is the first ticket moving ahead of o in line that is of a
// contract cycle with it and green on the current base, "" when none.
func (c *cycles) earlierGreen(ctx context.Context, o openPR) string {
	for _, k := range c.moving {
		if k == o.ticket.Key {
			return ""
		}
		i := slices.IndexFunc(c.line, func(x openPR) bool { return x.ticket.Key == k })
		if merge.ContractCycle(c.producers, o.ticket.Key, k) && c.isGreen(ctx, c.line[i]) {
			return k
		}
	}
	return ""
}

// Why a pull request of a contract cycle counts as green, as the line says
// it.
const (
	greenOnBase = "its CI passed on the current base"
	greenLags   = "its CI passed and it merges cleanly into the current base"
)

// isGreen is whether o's pull request's CI passed on a head holding its
// base's tip, or on its head where it may lag its base: under update_branch
// on_conflict a clean branch is never brought up to date, so waiting for
// its CI on the tip would hold the cycle for good. c.green then
// says why. A read that fails is logged and counts as not green.
func (c *cycles) isGreen(ctx context.Context, o openPR) bool {
	if g, ok := c.green[o.ticket.Key]; ok {
		return g != ""
	}
	g, err := c.readGreen(ctx, o)
	if err != nil {
		c.b.cfg.Log.Warn("read whether a pull request of a contract cycle is green on its base", "ticket", o.ticket.Key, "pr", o.ticket.PR, "err", err)
	}
	c.green[o.ticket.Key] = g
	return g != ""
}

// readGreen is why o counts as green, "" when it does not.
func (c *cycles) readGreen(ctx context.Context, o openPR) (string, error) {
	prs, err := c.b.cfg.PRs(o.repo())
	if err != nil {
		return "", err
	}
	p, err := prs.Pull(ctx, o.ticket.PR)
	if err != nil || p.State != github.Open || p.BaseRef == "" {
		return "", err //nolint:wrapcheck // GitHub errors name the pull request
	}
	checks, err := prs.Checks(ctx, p.HeadSHA)
	if err != nil || !checks.Passed() {
		return "", err //nolint:wrapcheck // as above
	}
	base, err := merge.ReadBase(ctx, prs, p)
	switch {
	case err != nil:
		return "", err //nolint:wrapcheck // ReadBase says what it read
	case base.Behind == 0:
		return greenOnBase, nil
	case c.b.mayLag(ctx, o.run, o.repo(), p):
		return greenLags, nil
	}
	return "", nil
}

// notInCycleWith are those of ahead not of a contract cycle with o: o may
// pass those that wait for it to merge.
func (c *cycles) notInCycleWith(o openPR, ahead []openPR) []openPR {
	return slices.DeleteFunc(slices.Clone(ahead), func(a openPR) bool {
		return merge.ContractCycle(c.producers, o.ticket.Key, a.ticket.Key)
	})
}

// tell logs that o goes first of its contract cycle, once for each choice.
func (c *cycles) tell(o openPR, why string) {
	var with []string
	for _, x := range c.line {
		if x.ticket.Key != o.ticket.Key && merge.ContractCycle(c.producers, o.ticket.Key, x.ticket.Key) {
			with = append(with, x.ticket.Key)
		}
	}
	if _, told := c.b.cycleTold.LoadOrStore(o.ticket.Key+">"+fmt.Sprint(with), true); told {
		return
	}
	c.b.cfg.Log.Info("contract cycle in the merge line: one green on the current base merges first",
		"repo", o.repo(), "first", o.ticket.Key, "with", with, "why", why)
}
