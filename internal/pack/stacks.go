package pack

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/toolallow"
)

// stacksPrefix starts each recipe's section name, as in [stacks.web].
const stacksPrefix = "stacks."

// sections names what a pack may hold, for an unknown section's error.
const sections = "a pack has [tracker], [crew], [git], [ci], [intake], [approval], [review], [build], [disk], [decisions], [plan], [stacks.<name>], [[reference]] and [[setup]]"

// recipeKeys are the keys a [stacks.<name>] section may hold.
var recipeKeys = []string{"repo", "compose", "setup_service", "setup", "image", "checks", "setup_checks", "test_command", "egress", "builder_allow", "builder_deny", "memory", "prepare", "image_build", "auto_rebuild"}

// Recipe is one repo's stack, kept in the pack so the repo itself need not
// change for afm. Each field is the run option of the same purpose, which a
// run's own option overrides. Compose paths are absolute, relative ones
// taken from the pack's directory; the files may use ${AFM_WORKTREE}, set
// per ticket, for build contexts and volumes.
type Recipe struct {
	Name         string
	Repo         string // the GitHub repo, owner/name, the recipe applies to
	Compose      []string
	SetupService string
	Setup        string
	Image        string // the in-stack check runner's image
	Checks       []string
	// SetupChecks are the Checks that prepare the stack, such as setup,
	// migrate or seed. The gate runs them first and again on every new
	// stack, never reusing a result from an earlier one.
	SetupChecks  []string
	TestCommand  string
	Egress       bool
	BuilderAllow []string
	// BuilderDeny are Bash(...) patterns the repo's builders and QA are
	// refused in every run, as disallowed tools no allowed pattern
	// overrides, such as Bash(make apply*) in a repo whose make apply
	// changes real infrastructure. No run option overrides them.
	BuilderDeny []string
	// Memory is the bytes one ticket's stack is expected to take at its
	// peak, written as "6g"; zero when the recipe does not say. The
	// capacity checks plan for it, or for the peak afm measured if larger.
	Memory int64
	// Prepare are shell commands afm runs on the host, with its own
	// permissions, in each new or resumed worktree before the stack and
	// builder start, such as fetching a checksum-pinned file the tests need.
	Prepare []string
	// ImageBuild is the folder Image is built from, absolute, a Docker
	// build context with its Dockerfile; empty when the pack does not
	// build it. afm compares its files with those the image was built
	// from.
	ImageBuild string
	// AutoRebuild lets afm rebuild a stale Image before the next stack
	// starts, while none of its stacks runs; off by default.
	AutoRebuild bool
}

// Recipe is the pack's recipe for a GitHub repo, if it has one. GitHub
// names are not case sensitive, so neither is this.
func (p Pack) Recipe(repo string) (Recipe, bool) {
	for _, r := range p.Stacks {
		if strings.EqualFold(r.Repo, repo) {
			return r, true
		}
	}
	return Recipe{}, false
}

// readStacks reads every [stacks.<name>] section, by name, refusing two
// recipes for one repo, since a run could not tell which applies.
func readStacks(tables map[string]table, dir string) ([]Recipe, error) {
	var out []Recipe
	for _, section := range slices.Sorted(maps.Keys(tables)) {
		name, ok := strings.CutPrefix(section, stacksPrefix)
		if !ok {
			continue
		}
		r, err := readRecipe(tables[section], section, name, dir)
		if err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(out, func(o Recipe) bool { return strings.EqualFold(o.Repo, r.Repo) }); i >= 0 {
			return nil, fmt.Errorf("[%s] and [%s] both apply to %s; give each repo one recipe", stacksPrefix+out[i].Name, section, r.Repo)
		}
		out = append(out, r)
	}
	return out, nil
}

func readRecipe(t table, section, name, dir string) (Recipe, error) {
	r := reader{t: t, section: section}
	if err := r.only(recipeKeys); err != nil {
		return Recipe{}, err
	}
	rec := Recipe{
		Name: name, Repo: r.str("repo"), Compose: r.list("compose"),
		SetupService: r.str("setup_service"), Setup: r.str("setup"),
		Image: r.str("image"), Checks: r.list("checks"), SetupChecks: r.list("setup_checks"), TestCommand: r.str("test_command"),
		Egress: r.flag("egress"), BuilderAllow: r.list("builder_allow"), Prepare: r.list("prepare"),
		BuilderDeny: r.list("builder_deny"), ImageBuild: r.str("image_build"), AutoRebuild: r.flag("auto_rebuild"),
	}
	for _, d := range rec.BuilderDeny {
		if err := toolallow.CheckDeny(d); err != nil && r.err == nil {
			return Recipe{}, fmt.Errorf("[%s] builder_deny: %w", section, err)
		}
	}
	if m := r.str("memory"); m != "" && r.err == nil {
		n, err := ParseSize(m)
		if err != nil {
			return Recipe{}, fmt.Errorf("[%s] memory: %w", section, err)
		}
		rec.Memory = n
	}
	switch {
	case r.err != nil:
		return Recipe{}, r.err
	case strings.TrimSpace(name) == "":
		return Recipe{}, fmt.Errorf("[%s] has no name; write [%sname]", section, stacksPrefix)
	case strings.TrimSpace(rec.Repo) == "":
		return Recipe{}, fmt.Errorf("[%s] has no repo, the GitHub repo it applies to", section)
	case len(rec.Compose) == 0:
		return Recipe{}, fmt.Errorf("[%s] has no compose files", section)
	case slices.ContainsFunc(rec.Compose, func(f string) bool { return strings.TrimSpace(f) == "" }):
		return Recipe{}, errors.New("[" + section + "] compose has a blank file name")
	case slices.ContainsFunc(rec.Prepare, func(c string) bool { return strings.TrimSpace(c) == "" }):
		return Recipe{}, errors.New("[" + section + "] prepare has a blank command")
	}
	for _, c := range rec.SetupChecks {
		if !slices.Contains(rec.Checks, c) {
			return Recipe{}, fmt.Errorf("[%s] setup_checks names %q, which is not one of its checks", section, c)
		}
	}
	if err := checkImageBuild(rec, section); err != nil {
		return Recipe{}, err
	}
	rec.ImageBuild = inDir(rec.ImageBuild, dir)
	for i, f := range rec.Compose {
		rec.Compose[i] = inDir(f, dir)
	}
	return rec, nil
}

// checkImageBuild refuses an image_build with no folder or no image to
// build, and an auto_rebuild with nothing to rebuild from.
func checkImageBuild(rec Recipe, section string) error {
	switch {
	case rec.ImageBuild != "" && strings.TrimSpace(rec.ImageBuild) == "":
		return errors.New("[" + section + "] image_build is blank")
	case rec.ImageBuild != "" && strings.TrimSpace(rec.Image) == "":
		return errors.New("[" + section + "] image_build needs image, the image it builds")
	case rec.AutoRebuild && rec.ImageBuild == "":
		return errors.New("[" + section + "] auto_rebuild needs image_build, the folder afm rebuilds the image from")
	}
	return nil
}
