// Package pack loads an organisation's pack: a directory holding which
// tracker it uses and that tracker's status names (pack.toml), the rules
// every agent follows (rules/), the plugins agents load (plugins/) and the
// setup steps a person does first. Organisation specifics live in packs,
// never in afm (docs/design.md, Configuration).
package pack

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/reference"
)

// FileName is the pack's settings file, at the top of its directory.
const FileName = "pack.toml"

// MaxRuleBytes caps the size of a pack's rules. They reach each agent
// inside one command-line argument with its role brief, and Linux refuses
// any argument over 128 KiB, so half of that is left for the brief.
const MaxRuleBytes = 64 << 10

// The tracker kinds a pack may name.
const (
	KindLinear  = "linear"
	KindFile    = "file"
	KindCommand = "command"
	KindGitHub  = "github"
)

// kinds are the tracker kinds, in the order errors name them.
var kinds = []string{KindGitHub, KindLinear, KindFile, KindCommand}

// Pack is one organisation's pack. Dir is empty for the default pack, which
// is afm with no pack: the run's own repository's GitHub issues, today's
// status names, no rules or plugins.
type Pack struct {
	Dir        string
	Tracker    Tracker
	Statuses   Statuses
	Setup      []Step
	Rules      []Rule
	PluginDirs []string // absolute paths, each passed to agents with --plugin-dir
	// Crew is [crew]: the role pools' bounds and the agent cap the pack
	// sets, by key (CrewKeys); a key left out keeps afm's default.
	Crew map[string]int
	// Git is [git]: the shapes of branch names, pull request titles and
	// commit subjects; one left out keeps afm's own.
	Git naming.Shapes
	// CI is [ci]: how the repo's checks are judged.
	CI CI
	// Stacks are the [stacks.<name>] recipes, by name: each repo's Docker
	// stack, setup and in-stack checks, kept in the pack rather than the repo.
	Stacks []Recipe
	// Intake is [intake]: skills swapped in for intake's built-in prompts.
	Intake Intake
	// Approval is [approval]: which steps wait for a person.
	Approval Approval
	// Review is [review]: how afm chases a pull request waiting on review.
	Review Review
	// Build is [build]: the extra tools builders may call.
	Build Build
	// Disk is [disk]: how much free disk a stack or check needs to start.
	Disk Disk
	// Decisions is [decisions]: which kinds of decision go to the tracker.
	Decisions Decisions
	// Plan is [plan]: the files every ticket appends to, which never hold
	// tickets apart.
	Plan Plan
	// References are the [[reference]] repos: repos a ticket's criteria
	// may lean on, which builders, QA and the architect read from a
	// read-only copy and never change.
	References []reference.Repo
}

// Review says how afm chases a pull request that waits on a person. Wait
// is how long review stays required before afm asks reviewers (zero is
// afm's default, two hours); Reviewers are those asked when the repo has
// no CODEOWNERS for the pull request's files, as logins or org/team; and
// Webhook is a Slack or Google Chat incoming webhook told of each pull
// request waiting on a person, none when empty. MergeOrder says whether
// a repo's pull requests are put to people in build order, one at a time
// (MergeInOrder), or each as soon as it is green (MergeAny, also empty).
// UpdateBranch says when afm brings an open pull request's branch up to
// date with its base: whenever the base moves (UpdateAlways, also empty),
// or only when it conflicts with the base or the base's rules require an
// up-to-date head (UpdateOnConflict).
// GateSkill, when set, is the pack's own review skill run as afm's review
// gate, and GateTools the extra tools the reviewer may use for it.
// GateMaySkip are what that gate may report as not run without holding the
// ticket, and GateMustRun what it must have run, each matched as words
// against the review's not-run items.
// GateRanArg, when set, is the flag with which the gate skill is given the
// file listing the checks afm ran and passed on the ticket's commit, and
// GateNotesArg the flag with which it is given its notes folder. GateWithQA
// starts the gate alongside QA once the checks pass, GateTimeCap stops a
// gate running longer and holds the ticket (zero is no cap), and
// GateSkipsQA (qa_with_gate = false) leaves out afm's own QA step.
type Review struct {
	Wait         time.Duration
	Reviewers    []string
	Webhook      string
	MergeOrder   string
	UpdateBranch string
	GateSkill    string
	GateTools    []string
	GateMaySkip  []string
	GateMustRun  []string
	GateRanArg   string
	GateNotesArg string
	GateWithQA   bool
	GateTimeCap  time.Duration
	GateSkipsQA  bool
}

// Merge orders: every green pull request is asked for approval at once, or
// per repo only the next in build order is, so each is approved once
// rather than again after every merge before it.
const (
	MergeAny     = "any"
	MergeInOrder = "in_order"
)

// CheckMergeOrder refuses a merge order afm does not know; empty keeps the
// pack's, else MergeAny.
func CheckMergeOrder(order string) error {
	switch order {
	case "", MergeAny, MergeInOrder:
		return nil
	}
	return fmt.Errorf("merge_order %q: use %q or %q", order, MergeInOrder, MergeAny)
}

// When afm updates a branch: whenever its base moves, or only when the
// pull request conflicts with it. Where every push dismisses approvals and
// the base does not require up-to-date branches, each update only re-runs
// CI and asks for approval again.
const (
	UpdateAlways     = "always"
	UpdateOnConflict = "on_conflict"
)

// CheckUpdateBranch refuses an update_branch afm does not know; empty is
// UpdateAlways.
func CheckUpdateBranch(when string) error {
	switch when {
	case "", UpdateAlways, UpdateOnConflict:
		return nil
	}
	return fmt.Errorf("update_branch %q: use %q or %q", when, UpdateAlways, UpdateOnConflict)
}

// Approval settings: a person approves, or the step runs straight through.
const (
	ApprovalHuman = "human"
	ApprovalAuto  = "auto"
)

// Approval says which steps wait for a person. Drafts is an intake's
// drafted tickets: a person approves each before any reaches the tracker
// (human, or left empty), or they are approved as they are drafted (auto).
type Approval struct {
	Drafts string
}

// CI says how a pull request's checks are judged. Reviews name the checks
// that are reviews, as GitHub shows them ("workflow / job") or by job alone:
// a failed one goes straight to a fix round with its comment, never a
// rerun, as a verdict does not change on one. Ignore name the checks, in
// the same forms, that do not count toward a pull request's CI verdict;
// every other check on its head counts, required by the branch rules or not.
// NoChecksGrace is how long a head may have no check at all before afm
// decides the repo reports none (zero is afm's default), and AllowNoChecks
// treats CI as passed then rather than holding the ticket. LocalOnly name
// the checks the repo runs only locally or by hand, never on a pull request,
// each by its command as the run's checks are: builders run them through
// run_check, and afm meets a criterion naming one by that recorded run on
// the pull request's head rather than waiting on GitHub.
type CI struct {
	Reviews       []string
	Ignore        []string
	LocalOnly     []string
	NoChecksGrace time.Duration
	AllowNoChecks bool
}

// CrewKeys are the keys [crew] may hold: each role pool's minimum and
// maximum, and max_agents, the cap on agents of all roles.
var CrewKeys = []string{"builder_min", "builder_max", "qa_min", "qa_max", "reviewer_min", "reviewer_max", "max_agents"}

// Tracker says which tracker the pack's tickets are in. Team (and Project,
// when set) is where pack checks list ready tickets. Program and Args are
// the command tracker's; Dir and Prefix the file tracker's; Repo and Prefix
// the GitHub tracker's, whose team is its prefix. Paths are absolute,
// relative ones taken from the pack's directory.
type Tracker struct {
	Kind    string
	Team    string
	Project string
	Program string
	Args    []string
	Dir     string
	Prefix  string
	// Repo is where a GitHub tracker's issues live, as owner/name.
	Repo string
}

// Statuses are the status names afm moves tickets to.
type Statuses struct {
	Ready    string // tickets ready to build
	Building string // while a builder works on it
	Review   string // once its pull request is open
	Done     string // once its pull request is merged
	// QAFailed is where a tester sends a done ticket back; afm then builds
	// it again with their comments. Empty, the default, turns that off.
	QAFailed string
	// Closed are statuses a ticket is closed in without its work done,
	// such as "WONT DO": afm never moves a ticket to one, and a blocker in
	// one holds nobody, as it will never merge. None by default.
	Closed []string
}

// Step is something a person must set up before the pack works, such as
// configuring an MCP server. Check is a shell command whose success means
// it is done, and Fix one afm may offer to run when it is not. Env, Path
// and Image are checks afm makes itself, where the server reads them: a
// variable set in the server's environment, a path that exists (from the
// home directory with ~/, else from the pack's), and an image in the local
// Docker. A step with no check is a to-do afm can only show the
// instructions of.
type Step struct {
	Name         string
	Instructions string
	Check        string
	Fix          string
	Env          string
	Path         string
	Image        string
}

// Checked reports whether afm can check the step at all.
func (s Step) Checked() bool {
	return strings.TrimSpace(s.Check+s.Env+s.Path+s.Image) != ""
}

// Rule is one file of rules/, its text trimmed.
type Rule struct {
	Name string
	Text string
}

// defaultStatuses are the names afm used before packs, kept for any a
// pack does not name.
var defaultStatuses = Statuses{Ready: "Todo", Building: "In Progress", Review: "In Review", Done: "Done"}

// Default is afm with no pack: GitHub issues in the run's own repository,
// which ForRepo names.
func Default() Pack {
	return Pack{Tracker: Tracker{Kind: KindGitHub}, Statuses: defaultStatuses}
}

// ForRepo is p with a GitHub tracker that names no repository, as the
// default pack's, given repo: its key prefix is team when set, as a run's
// --team, else GitHubPrefix(repo), and its team is its prefix. Any other
// tracker is left as it is.
func (p Pack) ForRepo(repo, team string) Pack {
	if p.Tracker.Kind != KindGitHub || p.Tracker.Repo != "" || repo == "" {
		return p
	}
	p.Tracker.Repo = repo
	p.Tracker.Prefix = cmp.Or(team, GitHubPrefix(repo))
	p.Tracker.Team = p.Tracker.Prefix
	return p
}

// GitHubPrefix is the key prefix a repository's issues get when none is
// named: the repository's name in capitals with everything but letters and
// digits taken out, from its first letter, so acme/my-web is MYWEB and
// acme/2fa is FA. A name with no letter has none, "".
func GitHubPrefix(repo string) string {
	_, name, ok := strings.Cut(repo, "/")
	if !ok {
		return ""
	}
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		letter := r >= 'A' && r <= 'Z'
		if letter || (b.Len() > 0 && r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Loaded reports whether the pack came from a directory.
func (p Pack) Loaded() bool { return p.Dir != "" }

// RuleText is the pack's rules, in file name order, a blank line apart:
// what is added after each agent's role brief.
func (p Pack) RuleText() string {
	texts := make([]string, len(p.Rules))
	for i, r := range p.Rules {
		texts[i] = r.Text
	}
	return strings.Join(texts, "\n\n")
}

// Load reads the pack in dir.
func Load(dir string) (Pack, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Pack{}, fmt.Errorf("pack %s: %w", dir, err)
	}
	path := filepath.Join(abs, FileName)
	data, err := os.ReadFile(path) //nolint:gosec // the operator names their own pack
	if err != nil {
		return Pack{}, fmt.Errorf("read pack: %w", err)
	}
	p, err := fromTOML(string(data), abs)
	if err != nil {
		return Pack{}, fmt.Errorf("%s: %w", path, err)
	}
	if p.Rules, err = readRules(filepath.Join(abs, "rules")); err != nil {
		return Pack{}, err
	}
	if p.PluginDirs, err = pluginDirs(filepath.Join(abs, "plugins")); err != nil {
		return Pack{}, err
	}
	return p, nil
}

// trackerKeys are the keys [tracker] may hold.
var trackerKeys = []string{"kind", "team", "project", "program", "args", "dir", "prefix", "repo", "ready", "building", "review", "done", "qa_failed", "closed"}

func fromTOML(data, dir string) (Pack, error) {
	doc, err := parseTOML(data)
	if err != nil {
		return Pack{}, err
	}
	if err := knownSections(doc); err != nil {
		return Pack{}, err
	}
	p := Pack{Dir: dir}
	if p.Stacks, err = readStacks(doc.tables, dir); err != nil {
		return Pack{}, err
	}
	if p.Tracker, p.Statuses, err = readTracker(doc.tables["tracker"], dir); err != nil {
		return Pack{}, err
	}
	if p.Crew, err = readCrew(doc.tables["crew"]); err != nil {
		return Pack{}, err
	}
	if p.Git, err = readGit(doc.tables["git"]); err != nil {
		return Pack{}, err
	}
	if p.CI, err = readCI(doc.tables["ci"]); err != nil {
		return Pack{}, err
	}
	if p.Intake, err = readIntake(doc.tables["intake"]); err != nil {
		return Pack{}, err
	}
	if p.Approval, err = readApproval(doc.tables["approval"]); err != nil {
		return Pack{}, err
	}
	if p.Review, err = readReview(doc.tables["review"]); err != nil {
		return Pack{}, err
	}
	if p.Build, err = readBuild(doc.tables["build"]); err != nil {
		return Pack{}, err
	}
	if p.Disk, err = readDisk(doc.tables["disk"]); err != nil {
		return Pack{}, err
	}
	if err := readWorkSections(doc, &p); err != nil {
		return Pack{}, err
	}
	if p.References, err = readReferences(doc.arrays["reference"], dir); err != nil {
		return Pack{}, err
	}
	if p.Setup, err = readSetup(doc.arrays["setup"]); err != nil {
		return Pack{}, err
	}
	return p, nil
}

// readWorkSections reads [decisions] and [plan] into p: how afm puts
// decisions to people and holds tickets apart.
func readWorkSections(doc document, p *Pack) error {
	var err error
	if p.Decisions, err = readDecisions(doc.tables["decisions"]); err != nil {
		return err
	}
	p.Plan, err = readPlan(doc.tables["plan"])
	return err
}

// readSetup reads the [[setup]] steps, in order.
func readSetup(ts []table) ([]Step, error) {
	var steps []Step
	for i, t := range ts {
		s, err := readStep(t)
		if err != nil {
			return nil, fmt.Errorf("setup step %d: %w", i+1, err)
		}
		steps = append(steps, s)
	}
	return steps, nil
}

// knownSections refuses a section a pack does not have, so a misspelt one
// is never silently ignored.
func knownSections(doc document) error {
	for name := range doc.tables {
		if !slices.Contains([]string{"tracker", "crew", "git", "ci", "intake", "approval", "review", "build", "disk", "decisions", "plan"}, name) && !strings.HasPrefix(name, stacksPrefix) {
			return fmt.Errorf("unknown section %q; %s", name, sections)
		}
	}
	for name := range doc.arrays {
		if name != "setup" && name != "reference" {
			return fmt.Errorf("unknown section %q; %s", name, sections)
		}
	}
	return nil
}

func readTracker(t table, dir string) (Tracker, Statuses, error) {
	if t == nil {
		return Tracker{}, Statuses{}, errors.New("no [tracker] section")
	}
	r := reader{t: t, section: "tracker"}
	if err := r.only(trackerKeys); err != nil {
		return Tracker{}, Statuses{}, err
	}
	tr := Tracker{
		Kind: r.str("kind"), Team: r.str("team"), Project: r.str("project"),
		Program: r.path("program", dir), Args: r.list("args"), Dir: r.path("dir", dir), Prefix: r.str("prefix"),
		Repo: r.str("repo"),
	}
	if tr.Kind == KindGitHub {
		tr.Prefix = cmp.Or(tr.Prefix, GitHubPrefix(tr.Repo))
		tr.Team = cmp.Or(tr.Team, tr.Prefix)
	}
	st := Statuses{
		Ready: r.status("ready", defaultStatuses.Ready), Building: r.status("building", defaultStatuses.Building),
		Review: r.status("review", defaultStatuses.Review), Done: r.status("done", defaultStatuses.Done),
		QAFailed: r.status("qa_failed", ""), Closed: r.list("closed"),
	}
	if r.err != nil {
		return Tracker{}, Statuses{}, r.err
	}
	if err := checkClosed(st); err != nil {
		return Tracker{}, Statuses{}, err
	}
	return tr, st, checkTracker(tr)
}

// checkClosed refuses a closed status that is blank or one afm moves
// tickets to: a ticket there would free the tickets it blocks while afm
// still works on it.
func checkClosed(st Statuses) error {
	for _, c := range st.Closed {
		if strings.TrimSpace(c) == "" {
			return errors.New("[tracker] closed has a blank status")
		}
		if slices.Contains([]string{st.Ready, st.Building, st.Review, st.Done, st.QAFailed}, c) {
			return fmt.Errorf("[tracker] closed names %q, a status afm moves tickets to", c)
		}
	}
	return nil
}

// readCrew reads [crew]; no section means none. Whether the numbers make
// workable pools is the scheduler's to say, once run options are added.
func readCrew(t table) (map[string]int, error) {
	if t == nil {
		return nil, nil
	}
	r := reader{t: t, section: "crew"}
	if err := r.only(CrewKeys); err != nil {
		return nil, err
	}
	crew := map[string]int{}
	for key := range t {
		crew[key] = r.count(key)
	}
	return crew, r.err
}

// gitKeys are the keys [git] may hold, and whether each names a branch.
var gitKeys = []struct {
	key    string
	branch bool
}{{"branch", true}, {"pr_title", false}, {"commit", false}}

// readGit reads [git]; no section, or a key left out, keeps afm's shape.
func readGit(t table) (naming.Shapes, error) {
	r := reader{t: t, section: "git"}
	if err := r.only([]string{"branch", "pr_title", "commit"}); err != nil {
		return naming.Shapes{}, err
	}
	g := naming.Shapes{Branch: r.str("branch"), Title: r.str("pr_title"), Commit: r.str("commit")}
	if r.err != nil {
		return naming.Shapes{}, r.err
	}
	for _, k := range gitKeys {
		if v, ok := t[k.key]; ok {
			if err := naming.Check(v.str, k.branch); err != nil {
				return naming.Shapes{}, fmt.Errorf("[git] %s %w", k.key, err)
			}
		}
	}
	return g, nil
}

// readCI reads [ci]; no section means no check is a review and none is
// ignored.
func readCI(t table) (CI, error) {
	r := reader{t: t, section: "ci"}
	if err := r.only([]string{"reviews", "ignore", "local_only", "no_checks_grace", "allow_no_checks"}); err != nil {
		return CI{}, err
	}
	ci := CI{Reviews: r.list("reviews"), Ignore: r.list("ignore"), LocalOnly: r.list("local_only"), AllowNoChecks: r.flag("allow_no_checks")}
	grace := r.str("no_checks_grace")
	if r.err != nil {
		return CI{}, r.err
	}
	if grace != "" {
		d, err := time.ParseDuration(grace)
		if err != nil || d <= 0 {
			return CI{}, fmt.Errorf("[ci] no_checks_grace %q: give a positive duration such as \"10m\"", grace)
		}
		ci.NoChecksGrace = d
	}
	blank := func(s string) bool { return strings.TrimSpace(s) == "" }
	if slices.ContainsFunc(ci.Reviews, blank) {
		return CI{}, errors.New("[ci] reviews has a blank check name")
	}
	if slices.ContainsFunc(ci.Ignore, blank) {
		return CI{}, errors.New("[ci] ignore has a blank check name")
	}
	if slices.ContainsFunc(ci.LocalOnly, blank) {
		return CI{}, errors.New("[ci] local_only has a blank check")
	}
	return ci, nil
}

// readApproval reads [approval]; no section, or no drafts key, leaves
// Drafts empty, which means a person approves them.
func readApproval(t table) (Approval, error) {
	r := reader{t: t, section: "approval"}
	if err := r.only([]string{"drafts"}); err != nil {
		return Approval{}, err
	}
	a := Approval{Drafts: r.str("drafts")}
	if r.err != nil {
		return Approval{}, r.err
	}
	switch a.Drafts {
	case "", ApprovalHuman, ApprovalAuto:
	default:
		return Approval{}, fmt.Errorf("[approval] drafts %q: use %q or %q", a.Drafts, ApprovalHuman, ApprovalAuto)
	}
	return a, nil
}

// readReview reads [review]; no section keeps afm's wait, asks no listed
// reviewers and tells no webhook.
func readReview(t table) (Review, error) {
	r := reader{t: t, section: "review"}
	if err := r.only([]string{"wait", "reviewers", "webhook", "merge_order", "update_branch", "gate_skill", "gate_tools", "gate_may_skip",
		"gate_must_run", "gate_ran_arg", "gate_notes_arg", "gate_with_qa", "gate_time_cap", "qa_with_gate"}); err != nil {
		return Review{}, err
	}
	wait, list, hook, order := r.str("wait"), r.list("reviewers"), r.str("webhook"), r.str("merge_order")
	update := r.str("update_branch")
	_, skillSet := t["gate_skill"]
	skill, tools := r.str("gate_skill"), r.list("gate_tools")
	maySkip, mustRun := r.list("gate_may_skip"), r.list("gate_must_run")
	run := readGateRun(&r)
	if r.err != nil {
		return Review{}, r.err
	}
	if err := CheckMergeOrder(order); err != nil {
		return Review{}, fmt.Errorf("[review] %w", err)
	}
	if err := CheckUpdateBranch(update); err != nil {
		return Review{}, fmt.Errorf("[review] %w", err)
	}
	if err := checkGate(skill, skillSet, tools); err != nil {
		return Review{}, fmt.Errorf("[review] %w", err)
	}
	if err := checkNotRun(skillSet, maySkip, mustRun); err != nil {
		return Review{}, fmt.Errorf("[review] %w", err)
	}
	if err := run.check(t, skillSet); err != nil {
		return Review{}, fmt.Errorf("[review] %w", err)
	}
	rv := Review{Reviewers: list, Webhook: hook, MergeOrder: order, UpdateBranch: update, GateSkill: strings.TrimSpace(skill), GateTools: tools,
		GateMaySkip: maySkip, GateMustRun: mustRun}
	run.apply(&rv)
	if wait != "" {
		d, err := time.ParseDuration(wait)
		if err != nil || d <= 0 {
			return Review{}, fmt.Errorf("[review] wait %q: give a positive duration such as \"2h\"", wait)
		}
		rv.Wait = d
	}
	if slices.ContainsFunc(list, func(s string) bool { return strings.TrimSpace(s) == "" }) {
		return Review{}, errors.New("[review] reviewers has a blank name")
	}
	if err := CheckWebhook(hook); err != nil {
		return Review{}, fmt.Errorf("[review] %w", err)
	}
	return rv, nil
}

// CheckWebhook refuses a webhook that is not an https URL, so a pull
// request's details never go out in the clear. Empty means none.
func CheckWebhook(hook string) error {
	if hook == "" {
		return nil
	}
	u, err := url.Parse(hook)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("webhook must be an https URL")
	}
	return nil
}

func checkTracker(tr Tracker) error {
	switch {
	case tr.Kind == "":
		return fmt.Errorf("[tracker] has no kind; give %s", orList(kinds))
	case !slices.Contains(kinds, tr.Kind):
		return fmt.Errorf("[tracker] kind %q is not %s", tr.Kind, orList(kinds))
	case tr.Kind == KindGitHub:
		return checkGitHub(tr)
	case tr.Team == "":
		return errors.New("[tracker] has no team, where pack checks list ready tickets")
	case tr.Kind == KindCommand && tr.Program == "":
		return errors.New("[tracker] kind command needs a program")
	case tr.Kind == KindFile && tr.Dir == "":
		return errors.New("[tracker] kind file needs a dir")
	case tr.Kind == KindFile && tr.Prefix == "":
		return errors.New("[tracker] kind file needs a prefix")
	case tr.Kind == KindFile && tr.Team != tr.Prefix:
		return fmt.Errorf("[tracker] team %q must equal prefix %q: a file tracker's team is its key prefix", tr.Team, tr.Prefix)
	}
	return nil
}

func orList(names []string) string {
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

var (
	repoShape   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	prefixShape = regexp.MustCompile(`^[A-Z][A-Z0-9]*$`)
)

// checkGitHub checks a GitHub tracker, its prefix and team already filled
// in from its repo when left out.
func checkGitHub(tr Tracker) error {
	switch {
	case tr.Repo == "":
		return errors.New(`[tracker] kind github needs a repo, where its issues live, as repo = "owner/name"`)
	case !repoShape.MatchString(tr.Repo):
		return fmt.Errorf("[tracker] repo %q is not owner/name", tr.Repo)
	case tr.Prefix == "":
		return fmt.Errorf("[tracker] repo %q's name has no letter to make a key prefix from; give a prefix, such as prefix = \"AFM\"", tr.Repo)
	case !prefixShape.MatchString(tr.Prefix):
		return fmt.Errorf("[tracker] prefix %q must be capital letters and digits, starting with a letter, as tickets are keyed AFM-42", tr.Prefix)
	case tr.Team != tr.Prefix:
		return fmt.Errorf("[tracker] team %q must equal prefix %q: a GitHub tracker's team is its key prefix", tr.Team, tr.Prefix)
	}
	return nil
}

func readStep(t table) (Step, error) {
	r := reader{t: t, section: "setup"}
	if err := r.only([]string{"name", "instructions", "check", "fix", "env", "path", "image"}); err != nil {
		return Step{}, err
	}
	s := Step{
		Name: r.str("name"), Instructions: r.str("instructions"), Check: r.str("check"), Fix: r.str("fix"),
		Env: r.str("env"), Path: r.str("path"), Image: r.str("image"),
	}
	blank := func(v string) bool { return strings.TrimSpace(v) == "" }
	switch {
	case r.err != nil:
		return Step{}, r.err
	case blank(s.Name):
		return Step{}, errors.New("no name")
	case blank(s.Instructions) && !s.Checked():
		return Step{}, fmt.Errorf("%q has no instructions and no check", s.Name)
	case !blank(s.Fix) && !s.Checked():
		return Step{}, fmt.Errorf("%q has a fix but no check to say whether it worked", s.Name)
	}
	return s, nil
}

// reader takes typed values from a table, keeping the first error.
type reader struct {
	t       table
	section string
	err     error
}

func (r *reader) only(keys []string) error {
	for k := range r.t {
		if !slices.Contains(keys, k) {
			return fmt.Errorf("[%s] has unknown key %q; it may hold %s", r.section, k, strings.Join(keys, ", "))
		}
	}
	return nil
}

func (r *reader) str(key string) string {
	v, ok := r.t[key]
	switch {
	case ok && v.isList && r.err == nil:
		r.err = fmt.Errorf("[%s] %s must be a string, not a list", r.section, key)
	case ok && v.isInt && r.err == nil:
		r.err = fmt.Errorf("[%s] %s must be a string in quotes, not a number", r.section, key)
	case ok && v.isBool && r.err == nil:
		r.err = fmt.Errorf("[%s] %s must be a string in quotes, not %s", r.section, key, v.str)
	}
	return v.str
}

// flag reads true or false; left out is false.
func (r *reader) flag(key string) bool {
	v, ok := r.t[key]
	if ok && !v.isBool && r.err == nil {
		r.err = fmt.Errorf("[%s] %s must be true or false", r.section, key)
	}
	return v.str == "true"
}

// count reads a whole number of zero or more.
func (r *reader) count(key string) int {
	v := r.t[key]
	n, err := strconv.Atoi(v.str)
	if r.err == nil && (!v.isInt || err != nil || n < 0) {
		r.err = fmt.Errorf("[%s] %s must be a whole number of zero or more, not %s", r.section, key, v.str)
	}
	return n
}

func (r *reader) list(key string) []string {
	v, ok := r.t[key]
	if ok && !v.isList && r.err == nil {
		r.err = fmt.Errorf("[%s] %s must be a list of strings", r.section, key)
	}
	return v.list
}

func (r *reader) path(key, dir string) string {
	return inDir(r.str(key), dir)
}

// inDir is p, taken from dir when relative.
func inDir(p, dir string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(dir, p)
}

func (r *reader) status(key, def string) string {
	if _, ok := r.t[key]; !ok {
		return def
	}
	s := r.str(key)
	if strings.TrimSpace(s) == "" && r.err == nil {
		r.err = fmt.Errorf("[%s] %s is blank; leave it out to keep %q", r.section, key, def)
	}
	return s
}

// readRules reads every file in dir, by name; no directory means no rules.
func readRules(dir string) ([]Rule, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read pack rules: %w", err)
	}
	var rules []Rule
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue // .DS_Store, an editor's swap file: not the pack's rules
		}
		isDir, err := followsToDir(dir, e)
		if err != nil {
			return nil, fmt.Errorf("read pack rule: %w", err)
		}
		if isDir {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name())) //nolint:gosec // the pack's own files
		if err != nil {
			return nil, fmt.Errorf("read pack rule: %w", err)
		}
		if text := strings.TrimSpace(string(data)); text != "" {
			rules = append(rules, Rule{Name: e.Name(), Text: text})
		}
	}
	if n := len(Pack{Rules: rules}.RuleText()); n > MaxRuleBytes {
		return nil, fmt.Errorf("pack rules in %s are %d bytes, over the %d an agent can be given; shorten them", dir, n, MaxRuleBytes)
	}
	return rules, nil
}

// pluginDirs lists every directory in dir, or link to one, by name; no
// directory means no plugins.
func pluginDirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read pack plugins: %w", err)
	}
	var dirs []string
	for _, e := range entries {
		isDir, err := followsToDir(dir, e)
		if err != nil {
			return nil, fmt.Errorf("read pack plugin: %w", err)
		}
		if isDir {
			dirs = append(dirs, filepath.Join(dir, e.Name()))
		}
	}
	return dirs, nil
}

// followsToDir reports whether entry e of dir is a directory, following a
// symlink so a pack may link to a checkout rather than copy it. A broken
// link is an error naming it, so it is not silently skipped.
func followsToDir(dir string, e os.DirEntry) (bool, error) {
	if e.Type()&os.ModeSymlink == 0 {
		return e.IsDir(), nil
	}
	info, err := os.Stat(filepath.Join(dir, e.Name()))
	if err != nil {
		return false, fmt.Errorf("follow link: %w", err)
	}
	return info.IsDir(), nil
}
