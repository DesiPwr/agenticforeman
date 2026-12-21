package api

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// updateProject changes only the project fields the body names (repo,
// github_repo, pack, base, checks, ci_local_only, test_commands and other_repos), with "by", who changes them. Like a
// settings change, it is refused when the project changed after it was
// read here. Runs already building keep the repo and checks they started
// with; the next run takes the new ones.
func (s *Server) updateProject(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.answer(w, nil, fmt.Errorf("read request: %w: %w", err, ErrInvalid))
		return
	}
	name := r.PathValue("name")
	p, err := s.b.Project(r.Context(), name)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	set, by, err := applyProjectUpdate(p, body)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	got, err := s.b.UpdateProject(r.Context(), name, set, by, p.Version)
	s.answer(w, got, err)
}

// applyProjectUpdate sets the fields body names on p, refusing a field that
// is not one of the project's own and a project no run could start from.
func applyProjectUpdate(p Project, body []byte) (Project, string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return Project{}, "", fmt.Errorf("read request: %w: %w", err, ErrInvalid)
	}
	by, err := takeBy(fields, "project")
	if err != nil {
		return Project{}, "", err
	}
	// Checks are a new slice, so the caller's project keeps its own.
	p.Options.Checks = slices.Clone(p.Options.Checks)
	texts := map[string]*string{"repo": &p.Options.Repo, "github_repo": &p.Options.GitHubRepo, "pack": &p.Pack, "base": &p.Options.Base,
		"repo_name": &p.Options.RepoName, "repo_description": &p.Options.RepoDescription, "repo_stack": &p.Options.RepoStack}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if err := setProjectField(&p, texts, name, fields[name]); err != nil {
			return Project{}, "", err
		}
	}
	return p, by, p.checkFields()
}

// setProjectField sets the project field name to raw: one of texts, or a
// list. A setting or an unknown name is refused.
func setProjectField(p *Project, texts map[string]*string, name string, raw json.RawMessage) error {
	switch t, ok := texts[name]; {
	case ok:
		if json.Unmarshal(raw, t) != nil {
			return fieldErr(name, "must be text")
		}
	case name == "checks":
		if json.Unmarshal(raw, &p.Options.Checks) != nil {
			return fieldErr(name, "must be a list of commands")
		}
	case name == "ci_local_only":
		return setLocalOnly(&p.Options, raw)
	case name == "test_commands":
		return setTestCommands(&p.Options, raw)
	case name == "other_repos":
		p.Options.OtherRepos = nil
		if json.Unmarshal(raw, &p.Options.OtherRepos) != nil {
			return fieldErr(name, "must be a list of repos, each with its GitHub repo and folder")
		}
	case (&Settings{}).fields()[name] != nil:
		return fieldErr(name, "is one of the project's settings: change it with PUT /projects/{name}/settings")
	default:
		return fieldErr(name, "is not a project field")
	}
	return nil
}

// setLocalOnly sets the project's local-only checks, by command, from raw:
// those a project without a pack names in place of [ci] local_only. Each is
// trimmed; an empty list clears them, an empty command is refused.
func setLocalOnly(o *RunOptions, raw json.RawMessage) error {
	var cmds []string
	if json.Unmarshal(raw, &cmds) != nil {
		return fieldErr("ci_local_only", "must be a list of commands")
	}
	o.CILocalOnly = make([]string, 0, len(cmds))
	for _, c := range cmds {
		if strings.TrimSpace(c) == "" {
			return fieldErr("ci_local_only", "must not hold an empty command")
		}
		o.CILocalOnly = append(o.CILocalOnly, strings.TrimSpace(c))
	}
	return nil
}

// checkFields refuses project fields no run could start from.
func (p Project) checkFields() error {
	for _, f := range []struct{ field, v string }{{"repo", p.Options.Repo}, {"github_repo", p.Options.GitHubRepo}, {"base", p.Options.Base}} {
		if strings.TrimSpace(f.v) == "" {
			return fieldErr(f.field, "is required")
		}
	}
	for _, c := range p.Options.Checks {
		if strings.TrimSpace(c) == "" {
			return fieldErr("checks", "must not hold an empty command")
		}
	}
	if err := checkOtherRepos(p.Options.GitHubRepo, p.Options.OtherRepos); err != nil {
		return fieldErr("other_repos", err.Error())
	}
	return nil
}

// takeBy removes "by" from fields and returns it: who changes what, which
// is required.
func takeBy(fields map[string]json.RawMessage, what string) (string, error) {
	var by string
	if raw, ok := fields["by"]; ok {
		if json.Unmarshal(raw, &by) != nil {
			return "", fieldErr("by", "must be text")
		}
		delete(fields, "by")
	}
	if strings.TrimSpace(by) == "" {
		return "", fieldErr("by", "who is changing the "+what+" is required")
	}
	return by, nil
}

// Changes lists the project fields that differ from p to q, as a settings
// change lists settings, so both read the same in a project's history.
func (p Project) Changes(q Project) []SettingChange {
	var out []SettingChange
	add := func(field, from, to string) {
		if from != to {
			out = append(out, SettingChange{Field: field, From: from, To: to})
		}
	}
	add("repo", p.Options.Repo, q.Options.Repo)
	add("github_repo", p.Options.GitHubRepo, q.Options.GitHubRepo)
	add("pack", p.Pack, q.Pack)
	add("base", p.Options.Base, q.Options.Base)
	add("repo_name", p.Options.RepoName, q.Options.RepoName)
	add("repo_description", p.Options.RepoDescription, q.Options.RepoDescription)
	add("repo_stack", p.Options.RepoStack, q.Options.RepoStack)
	add("checks", quoted(p.Options.Checks), quoted(q.Options.Checks))
	add("ci_local_only", quoted(p.Options.CILocalOnly), quoted(q.Options.CILocalOnly))
	add("test_commands", NamedList(p.Options.TestCommands), NamedList(q.Options.TestCommands))
	add("other_repos", repoList(p.Options.OtherRepos), repoList(q.Options.OtherRepos))
	return out
}

// NamedList writes named one-test commands by name, as afm project
// settings and a history entry show them: [e2e=npx playwright ... go=go
// test ...].
func NamedList(cmds map[string]string) string {
	parts := make([]string, 0, len(cmds))
	for _, name := range slices.Sorted(maps.Keys(cmds)) {
		parts = append(parts, name+"="+cmds[name])
	}
	return quoted(parts)
}

// testCommandName is a name for a one-test command: a word a builder
// types, such as go or e2e.
var testCommandName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// setTestCommands sets the project's named one-test commands from raw. Each
// command is trimmed and must be a one-test template; an empty map clears
// them.
func setTestCommands(o *RunOptions, raw json.RawMessage) error {
	var cmds map[string]string
	if json.Unmarshal(raw, &cmds) != nil {
		return fieldErr("test_commands", "must be a map of names to one-test commands")
	}
	o.TestCommands = nil
	for _, name := range slices.Sorted(maps.Keys(cmds)) {
		if !testCommandName.MatchString(name) {
			return fieldErr("test_commands", fmt.Sprintf("%q is not a name: use letters, digits, - and _", name))
		}
		cmd := strings.TrimSpace(cmds[name])
		if err := testCommandErr(cmd); err != nil {
			return fieldErr("test_commands", fmt.Sprintf("%s: %v", name, err))
		}
		if o.TestCommands == nil {
			o.TestCommands = map[string]string{}
		}
		o.TestCommands[name] = cmd
	}
	return nil
}

// repoList writes other repos one after another, each with its folder,
// base and checks, as a history entry reads them.
func repoList(repos []RepoOptions) string {
	parts := make([]string, 0, len(repos))
	for _, r := range repos {
		s := r.GitHubRepo + "=" + r.Repo
		if r.Base != "" {
			s += ",base=" + r.Base
		}
		if len(r.Checks) > 0 {
			s += ",checks=" + quoted(r.Checks)
		}
		for _, f := range []struct{ key, v string }{{"name", r.Name}, {"stack", r.Stack}, {"description", r.Description}} {
			if f.v != "" {
				s += "," + f.key + "=" + strconv.Quote(f.v)
			}
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " ")
}

// quoted writes commands so that one holding a space reads as one.
func quoted(cmds []string) string {
	return fmt.Sprintf("%q", cmds)
}
