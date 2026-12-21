package plan

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A planned ticket's role. A foundation ticket produces a surface and writes
// its contract first; a consumer builds against contracts it does not write.
const (
	RoleFoundation  = "foundation"
	RoleConsumer    = "consumer"
	RoleIndependent = "independent"
)

// Sizes, from the architect. The crew scaler and the build order use them.
const (
	SizeS = "S"
	SizeM = "M"
	SizeL = "L"
)

// Ticket is one ticket as the plan sees it: its unfinished blockers from the
// tracker, and the architect's classification. Description is what the
// architect reads; the saved plan leaves it out, as the tracker keeps it.
// BuildsOn is the other planned tickets whose code it needs, not only a
// shared contract: like a blocker, each must merge before it starts.
type Ticket struct {
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	Project     string   `json:"project,omitempty"`  // named in plans of picked tickets
	Repo        string   `json:"repo,omitempty"`     // the repo it is built in, owner/name; empty in older plans
	RepoWhy     string   `json:"repo_why,omitempty"` // why it is built there; empty in older plans
	Description string   `json:"-"`
	DependsOn   []string `json:"depends_on,omitempty"`
	// ClosedBlockers are its tracker blockers closed without their work
	// done, such as a question closed as won't do: they never merge, so it
	// waits for none of them, and the plan says so.
	ClosedBlockers []string `json:"closed_blockers,omitempty"`
	BuildsOn       []string `json:"builds_on,omitempty"`
	Produces       []string `json:"produces,omitempty"`
	// Guessed are the surfaces it produces that the planner could not show
	// it changes: no file under their paths is named in its criteria or by
	// the architect from reading the repo. It holds nobody back on them,
	// only adding there. Empty in older plans.
	Guessed  []string `json:"guessed,omitempty"`
	Consumes []string `json:"consumes,omitempty"`
	Size     string   `json:"size,omitempty"`
	// Criteria is CriteriaSum of its description when it was planned, so
	// a resume can tell whether its criteria changed since; empty in older
	// plans and for a ticket with no criteria.
	Criteria string `json:"criteria,omitempty"`
	// CIQuotes are its criteria asking the builder to quote a CI run, which
	// cannot exist before afm opens the pull request, flagged to reword.
	CIQuotes []string `json:"ci_quotes,omitempty"`
	// LocalOnly are its criteria naming a check no workflow runs on a pull
	// request, which afm meets by the builder's recorded run.
	LocalOnly []string `json:"local_only,omitempty"`
	// JoinedAfter are the run's tickets whose pull request was open when
	// this one joined the run after planning: it goes after each
	// of them, and none of them waits on it, so new work never holds back
	// a finished pull request. Empty for a ticket planned with the run.
	JoinedAfter []string `json:"joined_after,omitempty"`
	// Joined numbers, from 1, the tickets that joined the run after its
	// plan was approved, in the order they joined; 0 for one planned with
	// the run. A ticket waits on no contract of one that joined after it:
	// its plan never gave it that producer.
	Joined int `json:"joined,omitempty"`
}

// Entry is a ticket placed in the plan graph.
type Entry struct {
	Ticket
	Role              string   `json:"role"`
	WaitsForTickets   []string `json:"waits_for_tickets,omitempty"`
	WaitsForContracts []string `json:"waits_for_contracts,omitempty"`
	// BuildsOnBase is consumed surfaces no other ticket in the plan produces:
	// nobody will write their contract, so the ticket builds against them as
	// they are on the base branch.
	BuildsOnBase []string `json:"builds_on_base,omitempty"`
	// Branch and PRTitle are what the conductor names the ticket's branch
	// and pull request, from the plan's Naming.
	Branch  string `json:"branch,omitempty"`
	PRTitle string `json:"pr_title,omitempty"`
}

// Ready reports whether the ticket waits for nothing: no unfinished blocker
// and no consumed surface another ticket produces without a frozen contract.
func (e Entry) Ready() bool { return len(e.WaitsForTickets) == 0 && len(e.WaitsForContracts) == 0 }

// ConflictSet is tickets that must not be built at the same time, and the
// surface they collide on. Repo is the surface's repo in a plan of several
// repos, and empty in a plan of one.
type ConflictSet struct {
	Repo    string   `json:"repo,omitempty"`
	Surface string   `json:"surface"`
	Tickets []string `json:"tickets"`
	// Things are the exact functions, routes or types the tickets all
	// change, when the surface names them, and Why says why each relies on
	// them; empty in plans saved by an older afm.
	Things []string `json:"things,omitempty"`
	Why    string   `json:"why,omitempty"`
}

// Shown is the set's surface as a person reads it: repo:name in a plan of
// several repos, its name alone in a plan of one.
func (cs ConflictSet) Shown() string { return store.SurfaceRef(cs.Repo, cs.Surface) }

// HeldTicket is a ticket left out of the plan until a person answers a
// question about it.
type HeldTicket struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
	// Reference is set on a hold from the reference repo check: it names a
	// repo the pack does not list, or one afm could not copy. Placed again,
	// such a ticket has the check run again rather than the hold kept.
	Reference bool `json:"reference,omitempty"`
}

// Plan is the plan graph for one run.
type Plan struct {
	Surfaces     []Surface `json:"surfaces"`
	SurfacesFrom string    `json:"surfaces_from,omitempty"`
	// SurfaceMap is the kept map's file, in the repo; empty in plans saved
	// before maps were kept per epic.
	SurfaceMap   string        `json:"surface_map,omitempty"`
	Tickets      []Entry       `json:"tickets"`
	ConflictSets []ConflictSet `json:"conflict_sets,omitempty"`
	// Overlaps are each pair of tickets sharing a surface, classed defining
	// or additive. OverlapsClassed is false in a plan approved
	// before they were classed, which afm classes when its run next starts.
	Overlaps        []Overlap `json:"overlaps,omitempty"`
	OverlapsClassed bool      `json:"overlaps_classed,omitempty"`
	// OverlapsAsked is set once the planner was asked, on a continue, how the
	// tickets of the pairs the rule left unclassed touch their surface, so it
	// is not asked again.
	OverlapsAsked bool `json:"overlaps_asked,omitempty"`
	// ContractReleases are the contract waits an operator released by hand:
	// each ticket named merges without waiting for its writer.
	ContractReleases []ContractRelease `json:"contract_releases,omitempty"`
	// Unlinked are the tracker blockers dropped from their tickets' entries
	// while the run built, their tracker links removed.
	Unlinked []Unlink `json:"unlinked,omitempty"`
	// OrderLinks are the blocks links afm wrote in the tracker for the
	// order the plan infers once its run started, each with why, or why
	// writing it failed; OrderDisagrees the orders whose tracker link runs
	// the other way, left as they are. OrderLinked is set once every link
	// was written, so a continue writes none again. The links
	// recorded for contract waits, which afm no longer writes, are how the
	// ones it wrote before are known as its own.
	// EarlierContractLinks are those earlier runs of the epic wrote,
	// carried in when the run starts, so its scheduler knows them too.
	OrderLinks           []OrderLink  `json:"order_links,omitempty"`
	EarlierContractLinks []OrderLink  `json:"earlier_contract_links,omitempty"`
	OrderDisagrees       []OrderLink  `json:"order_disagrees,omitempty"`
	OrderLinked          bool         `json:"order_linked,omitempty"`
	Order                []string     `json:"order"`
	HeldTickets          []HeldTicket `json:"held,omitempty"`
	// Splits are the tickets the architect split into one ticket per repo
	// at planning, each with its parts and the contract between them. The
	// split ticket is held; its parts are planned.
	Splits []Split `json:"splits,omitempty"`
	// Picked is the keys a person picked, when the plan is of picked
	// tickets rather than a project's; the run then lists exactly these.
	// LeftOut is those of them not planned, and why.
	Picked  []string     `json:"picked,omitempty"`
	LeftOut []HeldTicket `json:"left_out,omitempty"`
	// TakesEpic is set on a plan of an epic, planned from its ready tickets
	// or from picked keys that were its whole set: its run takes tickets
	// filed under the epic after planning. A plan of only some of
	// an epic's tickets, or one saved before, takes only its own.
	TakesEpic bool `json:"takes_epic,omitempty"`
	// Naming is the shapes the plan is approved with; nil in plans saved
	// before they were recorded. In a plan of several repos it is the run's
	// own repo's.
	Naming *Naming `json:"naming,omitempty"`
	// SurfaceMaps and RepoNaming are kept in a plan of several repos, and
	// nil in a plan of one: each repo's surface map, the run's own repo
	// first, and the shapes of each repo besides the run's own, by
	// owner/name, as that repo's CLAUDE.md files state them.
	SurfaceMaps []RepoMap         `json:"surface_maps,omitempty"`
	RepoNaming  map[string]Naming `json:"repo_naming,omitempty"`
	// Base is the run's own repo's base branch and RepoBases each other
	// repo's, by owner/name, as the plan resolved them: approved with the
	// plan, the run builds on them. Empty in plans saved before.
	Base      string            `json:"base,omitempty"`
	RepoBases map[string]string `json:"repo_bases,omitempty"`
	// Repos are the run's repos and their clones, the run's own first, in
	// a plan of several repos: a person may move a ticket to any of them
	// before approving, and its surfaces are classified again there.
	Repos []Repo `json:"repos,omitempty"`
	// SharedAppend are the pack's files every ticket appends to, as globs,
	// when the plan was made: a conflict confined to them is no design
	// clash in the run's record.
	SharedAppend []string `json:"shared_append,omitempty"`
	// LocalOnlyProject is the kept project the run was planned from when that
	// project has no pack: a check no workflow runs on pull requests is then
	// named with afm project set, not a pack's [ci] local_only. Empty when
	// there is a pack, or no project.
	LocalOnlyProject string `json:"local_only_project,omitempty"`
	// Foundation is the architect's proposal to split a foundation ticket
	// out of the plan, so tickets chained on shared new design build at
	// once, with what the operator did with it; nil when none was
	// proposed. ChainStands says why a long chain got no proposal.
	Foundation  *FoundationProposal `json:"foundation,omitempty"`
	ChainStands string              `json:"chain_stands,omitempty"`
}

// RepoMap is one repo's surface map in a plan of several repos: where it
// came from and its file, relative to that repo.
type RepoMap struct {
	Repo string `json:"repo"`
	From string `json:"from"`
	Path string `json:"path"`
}

// ShapesFor are the naming shapes of tickets built in repo: that repo's
// own, else the plan's.
func (p Plan) ShapesFor(repo string) naming.Shapes {
	for r, n := range p.RepoNaming {
		if strings.EqualFold(r, repo) {
			return n.Shapes()
		}
	}
	if p.Naming == nil {
		return naming.Shapes{}
	}
	return p.Naming.Shapes()
}

// Derive builds the plan graph from classified tickets. frozen names the
// surfaces whose contract is already frozen, so their consumers need not
// wait, as SurfaceKey names them. Everything here is rule, not judgment, so
// it is code.
func Derive(surfaces []Surface, tickets []Ticket, frozen map[string]bool) Plan {
	p := Plan{Surfaces: surfaces}
	keys := newSurfaceKeys(surfaces, tickets)
	shared := keys.shared()
	producers := map[string][]string{}
	joinedAfter := map[string][]string{}
	// guessedBy are, by surface, the producers only guessed to change it,
	// whose contract nobody waits for.
	guessedBy := map[string][]string{}
	byKey := map[string]Ticket{}
	for _, t := range tickets {
		joinedAfter[t.Key], byKey[t.Key] = t.JoinedAfter, t
		for _, s := range t.Produces {
			k := keys.of(t, s)
			producers[k] = append(producers[k], t.Key)
			if keys.guessed(t, s, k) {
				guessedBy[k] = append(guessedBy[k], t.Key)
			}
		}
	}
	for _, t := range tickets {
		e := Entry{Ticket: t, Role: role(t), WaitsForTickets: mergeFirst(t)}
		for _, s := range t.Consumes {
			k := keys.of(t, s)
			// Only another ticket can write the contract, as in the store's
			// UnfrozenConsumed: a ticket cannot wait on itself, nor on one
			// that joined the run while its pull request was open. Producers
			// of a surface held by several only add to it, an additive
			// overlap: the ticket builds from the base beside them.
			// Nor does it wait on one that joined the run after it, as
			// ContractWaits says.
			others := !shared[k] && slices.ContainsFunc(producers[k], func(key string) bool {
				return key != t.Key && !slices.Contains(joinedAfter[key], t.Key) && !slices.Contains(guessedBy[k], key) &&
					!joinedLater(byKey[key], t)
			})
			switch {
			case !others:
				e.BuildsOnBase = append(e.BuildsOnBase, k)
			case !frozen[k]:
				e.WaitsForContracts = append(e.WaitsForContracts, k)
			}
		}
		p.Tickets = append(p.Tickets, e)
	}
	slices.SortFunc(p.Tickets, func(a, b Entry) int { return compareKeys(a.Key, b.Key) })
	p.ConflictSets = conflictSets(producers, keys.design)
	p.Overlaps, p.OverlapsClassed = classOverlaps(surfaces, tickets), true
	p.Order = order(p.Tickets)
	return p
}

// surfaceKeys names a ticket's surfaces in the plan graph. A surface is one
// of a repo's, so in a plan of several repos a ticket's surface is
// repo:name: its own repo's surface of that name when the map has one,
// else the one the map gives no repo, else the one repo's that has it (a
// web ticket consuming the backend's API). A surface with no repo is one
// surface for every ticket, as the store keeps it in the run's own repo, so
// it is keyed by name alone. A plan of one repo keys surfaces by name alone,
// as before.
type surfaceKeys struct {
	multi    bool
	surfaces []Surface
}

func newSurfaceKeys(surfaces []Surface, tickets []Ticket) surfaceKeys {
	return surfaceKeys{multi: multiRepo(surfaces, tickets), surfaces: surfaces}
}

func (k surfaceKeys) of(t Ticket, name string) string {
	if !k.multi {
		return name
	}
	var repos []string
	unqualified := false
	for _, s := range k.surfaces {
		switch {
		case s.Repo != "" && store.SurfaceRef(s.Repo, s.Name) == name:
			// Another repo's surface the ticket consumes, named repo:name.
			return name
		case s.Name != name:
		case s.Repo == t.Repo:
			return store.SurfaceRef(t.Repo, name)
		case s.Repo == "":
			unqualified = true
		default:
			repos = append(repos, s.Repo)
		}
	}
	if unqualified {
		return name
	}
	if len(repos) == 1 {
		return store.SurfaceRef(repos[0], name)
	}
	return store.SurfaceRef(t.Repo, name)
}

// shared is the plan graph's keys of the map's surfaces tickets only add
// to: additive ones, documentation and shared-append files, whose
// producers write no contract another waits for.
func (k surfaceKeys) shared() map[string]bool {
	out := map[string]bool{}
	for _, s := range k.surfaces {
		if s.Shared() {
			out[k.keyOf(s)] = true
		}
	}
	return out
}

// design reports whether the surface keyed key is held alone, a design
// tickets rely on, with the map's surface. One the map does not
// name is held, as Plan.Shared holds it: nothing shows it is only files.
func (k surfaceKeys) design(key string) (Surface, bool) {
	for _, s := range k.surfaces {
		if k.keyOf(s) == key {
			return s, s.Exclusive()
		}
	}
	return Surface{Name: key}, true
}

// guessed reports whether t only guessed it changes its surface name,
// keyed k. A contract surface is never a guess, even in a plan saved
// with one marked so by an older afm: a contract another ticket uses is a
// real dependency.
func (k surfaceKeys) guessed(t Ticket, name, key string) bool {
	return slices.Contains(t.Guessed, name) && !slices.ContainsFunc(k.surfaces, func(s Surface) bool {
		return s.Contract != "" && k.keyOf(s) == key
	})
}

// keyOf is the plan graph's key of the map's surface s.
func (k surfaceKeys) keyOf(s Surface) string {
	if k.multi {
		return store.SurfaceRef(s.Repo, s.Name)
	}
	return s.Name
}

// SurfaceOf is how the plan graph names the surface t calls name, so a
// producer and a consumer in different repos are matched on one surface.
func (p Plan) SurfaceOf(t Ticket, name string) string {
	tickets := make([]Ticket, len(p.Tickets))
	for i, e := range p.Tickets {
		tickets[i] = e.Ticket
	}
	return newSurfaceKeys(p.Surfaces, tickets).of(t, name)
}

// SurfaceKey is how the plan graph names a surface of the map, as Derive's
// frozen map is keyed.
func SurfaceKey(surfaces []Surface, tickets []Ticket, s Surface) string {
	if !multiRepo(surfaces, tickets) {
		return s.Name
	}
	return store.SurfaceRef(s.Repo, s.Name)
}

// multiRepo reports whether the tickets and surfaces name more than one
// repo between them.
func multiRepo(surfaces []Surface, tickets []Ticket) bool {
	seen := map[string]bool{}
	for _, t := range tickets {
		if t.Repo != "" {
			seen[t.Repo] = true
		}
	}
	for _, s := range surfaces {
		if s.Repo != "" {
			seen[s.Repo] = true
		}
	}
	return len(seen) > 1
}

// MultiRepo reports whether the plan spans more than one repo, when its
// surfaces are shown as repo:name.
func (p Plan) MultiRepo() bool {
	tickets := make([]Ticket, len(p.Tickets))
	for i, e := range p.Tickets {
		tickets[i] = e.Ticket
	}
	return multiRepo(p.Surfaces, tickets)
}

// ShowSurface is one of the plan's surfaces as a person reads it.
func (p Plan) ShowSurface(s Surface) string {
	return store.ShowSurface(p.MultiRepo(), s.Repo, s.Name)
}

// mergeFirst is every ticket t must see merged before it starts: its tracker
// blockers and the tickets it builds on are the same wait.
func mergeFirst(t Ticket) []string {
	if len(t.BuildsOn) == 0 {
		return t.DependsOn
	}
	keys := slices.Concat(t.DependsOn, t.BuildsOn)
	slices.SortFunc(keys, compareKeys)
	return slices.Compact(keys)
}

func role(t Ticket) string {
	switch {
	case len(t.Produces) > 0:
		return RoleFoundation
	case len(t.Consumes) > 0:
		return RoleConsumer
	}
	return RoleIndependent
}

// conflictSets puts the producers of each design surface in one set when
// there are two or more: tickets changing a contract, schema or migration
// order each relies on never build at once. Producers of any
// other surface only share its files, so they build at once; a clash in a
// file they both edit is caught as any other change's is, when the first
// merges and the base is merged into the other, its builder resolving the
// conflict and its checks run again.
func conflictSets(producers map[string][]string, designOf func(string) (Surface, bool)) []ConflictSet {
	var out []ConflictSet
	for s, keys := range producers {
		sf, design := designOf(s)
		if len(keys) < 2 || !design {
			continue
		}
		keys = slices.Clone(keys)
		slices.SortFunc(keys, compareKeys)
		cs := ConflictSet{Surface: s, Tickets: keys, Things: slices.Clone(sf.Symbols)}
		// A key is repo:name in a plan of several repos; a repo is
		// owner/name and has no colon, so the first one splits them.
		if repo, name, ok := strings.Cut(s, ":"); ok && strings.Contains(repo, "/") {
			cs.Repo, cs.Surface = repo, name
		}
		cs.Why = designWhy(cs, sf)
		out = append(out, cs)
	}
	slices.SortFunc(out, func(a, b ConflictSet) int {
		return cmp.Or(strings.Compare(a.Surface, b.Surface), strings.Compare(a.Repo, b.Repo))
	})
	return out
}

// designWhy says what the set's tickets all change and why each relies on
// it: the exact things when the surface names them, else its design.
func designWhy(cs ConflictSet, s Surface) string {
	all, others := "all", "the others"
	if len(cs.Tickets) == 2 {
		all, others = "both", "the other"
	}
	why := fmt.Sprintf("%s %s change %s, and each relies on it as %s leaves it, so they never build at once",
		joinAnd(cs.Tickets), all, designThing(s, cs.Shown()), others)
	if s.Learned != "" {
		why += " (" + s.Learned + ")"
	}
	return why
}

// designThing names the design of surface s, shown as shown: its symbols,
// else its contract, else its migration order, else the surface itself.
func designThing(s Surface, shown string) string {
	switch {
	case len(s.Symbols) > 0:
		return strings.Join(s.Symbols, ", ") + " in " + shown
	case s.Contract != "":
		return "the contract " + s.Contract + " of " + shown
	case s.Owner == hub.RoleDB:
		return "the migration order of " + shown
	}
	return "the design of " + shown
}

// order is the build order (docs/design.md, Brokering): foundation tickets
// first, then tickets that unblock the most others, then smaller ones so
// slots free sooner, then by ticket number.
func order(entries []Entry) []string {
	unblocks := map[string]int{}
	consumers := map[string]int{}
	for _, e := range entries {
		for _, s := range e.Consumes {
			consumers[s]++
		}
		for _, d := range e.WaitsForTickets {
			unblocks[d]++
		}
	}
	for _, e := range entries {
		for _, s := range e.Produces {
			unblocks[e.Key] += consumers[s]
		}
	}
	sorted := slices.Clone(entries)
	slices.SortStableFunc(sorted, func(a, b Entry) int {
		return cmp.Or(
			cmp.Compare(boolRank(a.Role != RoleFoundation), boolRank(b.Role != RoleFoundation)),
			cmp.Compare(unblocks[b.Key], unblocks[a.Key]),
			cmp.Compare(sizeRank(a.Size), sizeRank(b.Size)),
			compareKeys(a.Key, b.Key),
		)
	})
	out := make([]string, len(sorted))
	for i, e := range sorted {
		out[i] = e.Key
	}
	return joinersAfter(out, entries)
}

// joinersAfter is order with each ticket that joined the run moved just
// after the last of those whose pull request was open when it joined. Those
// joined earlier themselves, so the moves settle; the passes are bounded
// anyway.
func joinersAfter(order []string, entries []Entry) []string {
	for range entries {
		moved := false
		for _, e := range entries {
			at := slices.Index(order, e.Key)
			last := -1
			for _, k := range e.JoinedAfter {
				last = max(last, slices.Index(order, k))
			}
			if at < 0 || last < at {
				continue
			}
			order = slices.Insert(slices.Delete(order, at, at+1), last, e.Key)
			moved = true
		}
		if !moved {
			break
		}
	}
	return order
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// sizeRank orders S before M before L; an unknown size counts as M.
func sizeRank(size string) int {
	switch size {
	case SizeS:
		return 0
	case SizeL:
		return 2
	}
	return 1
}

// compareKeys orders ticket keys by team, then number, so DEV-9 comes before
// DEV-10.
func compareKeys(a, b string) int {
	ap, an := splitKey(a)
	bp, bn := splitKey(b)
	return cmp.Or(strings.Compare(ap, bp), cmp.Compare(an, bn), strings.Compare(a, b))
}

func splitKey(k string) (string, int) {
	i := strings.LastIndex(k, "-")
	if i < 0 {
		return k, 0
	}
	n, err := strconv.Atoi(k[i+1:])
	if err != nil {
		return k, 0
	}
	return k[:i], n
}

// Ticket returns the planned ticket with key.
func (p Plan) Ticket(key string) (Entry, bool) {
	i := slices.IndexFunc(p.Tickets, func(e Entry) bool { return e.Key == key })
	if i < 0 {
		return Entry{}, false
	}
	return p.Tickets[i], true
}

// WaitsFor is the planned tickets key waits to see merged before it starts:
// those it builds on and its tracker blockers. A blocker outside the plan
// is left to the tracker, which lists key as blocked until it is done.
func (p Plan) WaitsFor(key string) []string {
	e, ok := p.Ticket(key)
	if !ok {
		return nil
	}
	var out []string
	for _, k := range e.WaitsForTickets {
		if k != key && p.Planned(k) {
			out = append(out, k)
		}
	}
	return out
}

// MergesAfter is the planned tickets key's pull request merges after, in
// key order: those it waits for (WaitsFor) and the producers of the
// surfaces it consumes, but those it overlaps additively, which merge in
// either order, and those an operator released it from waiting on.
func (p Plan) MergesAfter(key string) []string {
	if !p.Planned(key) {
		return nil
	}
	out := p.WaitsFor(key)
	for _, o := range p.Tickets {
		if p.ContractOf(key, o.Key) != "" {
			out = append(out, o.Key)
		}
	}
	slices.SortFunc(out, compareKeys)
	return slices.Compact(out)
}

// Planned reports whether key was placed in the plan graph. A ticket held
// for a person, or added after planning, was not.
func (p Plan) Planned(key string) bool {
	_, ok := p.Ticket(key)
	return ok
}

// Rank is key's place in the build order; a ticket not in the plan comes
// after every planned one.
func (p Plan) Rank(key string) int {
	if i := slices.Index(p.Order, key); i >= 0 {
		return i
	}
	return len(p.Order)
}

// Conflicts reports whether a and b share a conflict set, so must not build
// at the same time.
func (p Plan) Conflicts(a, b string) bool {
	_, ok := p.Shared(a, b)
	return ok
}

// Shared is the surface of the conflict set a and b share, if they share one,
// so a ticket waiting for another can say what they collide on. A set on
// documentation, kept by a plan approved before docs made none, keeps nobody
// apart, nor does one on which the pair's overlap was classed additive by the
// operator or the planner.
func (p Plan) Shared(a, b string) (string, bool) {
	if a == b {
		return "", false
	}
	for _, cs := range p.ConflictSets {
		if slices.Contains(cs.Tickets, a) && slices.Contains(cs.Tickets, b) && p.exclusive(cs) && !p.Additive(a, b, cs.Shown()) {
			return cs.Shown(), true
		}
	}
	return "", false
}

// exclusive reports whether the conflict set's surface is held alone; one
// the plan's map does not name is, as when the set was made.
func (p Plan) exclusive(cs ConflictSet) bool {
	i := slices.IndexFunc(p.Surfaces, func(s Surface) bool { return s.Name == cs.Surface && (cs.Repo == "" || s.Repo == cs.Repo) })
	return i < 0 || p.Surfaces[i].Exclusive()
}

// OpenWhenJoined reports whether joiner joined the run while open's pull
// request was open: open merges first and waits on none of joiner's
// contracts, shared surfaces or files.
func (p Plan) OpenWhenJoined(open, joiner string) bool {
	e, ok := p.Ticket(joiner)
	return ok && slices.Contains(e.JoinedAfter, open)
}

// Keys are the planned tickets in build order.
func (p Plan) Keys() []string { return slices.Clone(p.Order) }

// Hold leaves key out of the build until a person answers why.
func (p *Plan) Hold(key, reason string) {
	p.HeldTickets = append(p.HeldTickets, HeldTicket{Key: key, Reason: reason})
}

// Held reports whether key is held for a person, and why.
func (p Plan) Held(key string) (string, bool) {
	for _, h := range p.HeldTickets {
		if h.Key == key {
			return h.Reason, true
		}
	}
	return "", false
}

// HeldOnReference reports whether p holds key on the reference repo check.
func (p Plan) HeldOnReference(key string) bool {
	return slices.ContainsFunc(p.HeldTickets, func(h HeldTicket) bool { return h.Key == key && h.onReference() })
}

// onReference reports whether h is a hold from the reference repo check:
// marked so, or, in a plan saved before holds were marked, by its reason.
func (h HeldTicket) onReference() bool {
	return h.Reference || strings.Contains(h.Reason, unlistedReferenceText) || strings.HasPrefix(h.Reason, uncopiedReferenceText)
}

// TrackerBlockers is the planned blockers key's own tracker links gave it
// at planning: its DependsOn but those it also builds on. A split part has
// none, as its DependsOn are the blockers of the ticket it was split from,
// which the tracker does not link to it.
func (p Plan) TrackerBlockers(key string) []string {
	e, ok := p.Ticket(key)
	if !ok || p.splitPart(key) {
		return nil
	}
	var out []string
	for _, k := range e.DependsOn {
		if !slices.Contains(e.BuildsOn, k) {
			out = append(out, k)
		}
	}
	return out
}

// splitPart reports whether key is a part the architect split a ticket into.
func (p Plan) splitPart(key string) bool {
	return slices.ContainsFunc(p.Splits, func(s Split) bool {
		return slices.ContainsFunc(s.Parts, func(pt SplitPart) bool { return pt.Key == key })
	})
}

// Unlink is a tracker blocker dropped from a ticket's plan entry once its
// tracker link was removed.
type Unlink struct {
	Ticket  string `json:"ticket"`
	Blocker string `json:"blocker"`
}

// WithoutBlocker is the plan with blocker dropped from key's entry, as
// its tracker link was removed: key neither starts nor merges after it.
// It reports false, the plan unchanged, unless blocker is one of key's
// TrackerBlockers. The plan it is made from is left as it was.
func (p Plan) WithoutBlocker(key, blocker string) (Plan, bool) {
	if !slices.Contains(p.TrackerBlockers(key), blocker) {
		return p, false
	}
	i := slices.IndexFunc(p.Tickets, func(e Entry) bool { return e.Key == key })
	drop := func(keys []string) []string {
		return slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return k == blocker })
	}
	p.Tickets = slices.Clone(p.Tickets)
	e := p.Tickets[i]
	e.DependsOn, e.WaitsForTickets = drop(e.DependsOn), drop(e.WaitsForTickets)
	p.Tickets[i] = e
	p.Unlinked = append(slices.Clone(p.Unlinked), Unlink{Ticket: key, Blocker: blocker})
	return p, true
}
