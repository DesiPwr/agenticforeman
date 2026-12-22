package pack

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultIsGitHubWithTodaysStatuses(t *testing.T) {
	p := Default()
	want := Pack{
		Tracker:  Tracker{Kind: KindGitHub},
		Statuses: Statuses{Ready: "Todo", Building: "In Progress", Review: "In Review", Done: "Done"},
	}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("Default() = %+v, want %+v", p, want)
	}
	if p.Loaded() {
		t.Error("the default pack says it was loaded from a directory")
	}
}

func TestLoadReadsEveryPart(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), `# An organisation's pack.
[tracker]
kind = "command"
program = "bin/jira-afm"   # relative to the pack
args = ["--site", "example.atlassian.net", 'C:\x', "say \"hi\", # ok"]
team = "J"
project = "Payments"
ready = "To Do"
building = "In Progress"
review = "Code Review"
done = "Closed"
qa_failed = "QA Failed"
closed = ["WONT DO", "Duplicate"]

[[setup]]
name = "Atlassian MCP"
instructions = "Configure the Atlassian MCP with your own login."

[[setup]]
name = "Jira token"
instructions = "Put JIRA_TOKEN in afm's environment # not a comment."
`)
	writeFile(t, filepath.Join(dir, "rules", "b-style.md"), "Write short commits.\n")
	writeFile(t, filepath.Join(dir, "rules", "a-tests.md"), "\nTest first.\n")
	writeFile(t, filepath.Join(dir, "plugins", "jira", "plugin.json"), "{}")
	writeFile(t, filepath.Join(dir, "plugins", "review", "plugin.json"), "{}")
	writeFile(t, filepath.Join(dir, "plugins", "README.md"), "not a plugin")

	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	abs, _ := filepath.Abs(dir)
	want := Pack{
		Dir: abs,
		Tracker: Tracker{
			Kind: KindCommand, Program: filepath.Join(abs, "bin", "jira-afm"),
			Args: []string{"--site", "example.atlassian.net", `C:\x`, `say "hi", # ok`}, Team: "J", Project: "Payments",
		},
		Statuses: Statuses{Ready: "To Do", Building: "In Progress", Review: "Code Review", Done: "Closed", QAFailed: "QA Failed",
			Closed: []string{"WONT DO", "Duplicate"}},
		Setup: []Step{
			{Name: "Atlassian MCP", Instructions: "Configure the Atlassian MCP with your own login."},
			{Name: "Jira token", Instructions: "Put JIRA_TOKEN in afm's environment # not a comment."},
		},
		Rules:      []Rule{{Name: "a-tests.md", Text: "Test first."}, {Name: "b-style.md", Text: "Write short commits."}},
		PluginDirs: []string{filepath.Join(abs, "plugins", "jira"), filepath.Join(abs, "plugins", "review")},
	}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("Load =\n%+v\nwant\n%+v", p, want)
	}
	if !p.Loaded() {
		t.Error("a loaded pack says it was not loaded")
	}
}

func TestLoadDefaultsAndFileTracker(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"file\"\ndir = \"tickets\"\nprefix = \"T\"\nteam = \"T\"\nready = \"Ready\"\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	abs, _ := filepath.Abs(dir)
	if p.Tracker.Dir != filepath.Join(abs, "tickets") || p.Tracker.Prefix != "T" {
		t.Errorf("file tracker = %+v", p.Tracker)
	}
	want := Statuses{Ready: "Ready", Building: "In Progress", Review: "In Review", Done: "Done"}
	if !reflect.DeepEqual(p.Statuses, want) {
		t.Errorf("statuses = %+v, want %+v (unnamed ones keep today's names)", p.Statuses, want)
	}
	if p.Rules != nil || p.PluginDirs != nil || p.Setup != nil {
		t.Errorf("a pack with no rules, plugins or setup has %+v", p)
	}
}

func TestLoadRefuses(t *testing.T) {
	tests := []struct {
		name, toml, want string
	}{
		{"no tracker kind", "[tracker]\nteam = \"J\"\n", "kind"},
		{"unknown kind", "[tracker]\nkind = \"jira\"\nteam = \"J\"\n", `"jira"`},
		{"unknown kind names github", "[tracker]\nkind = \"jira\"\nteam = \"J\"\n", "github"},
		{"no team", "[tracker]\nkind = \"linear\"\n", "team"},
		{"command without program", "[tracker]\nkind = \"command\"\nteam = \"J\"\n", "program"},
		{"file without dir", "[tracker]\nkind = \"file\"\nteam = \"T\"\nprefix = \"T\"\n", "dir"},
		{"file without prefix", "[tracker]\nkind = \"file\"\nteam = \"T\"\ndir = \"x\"\n", "prefix"},
		{"unknown key", "[tracker]\nkind = \"linear\"\nteam = \"J\"\nreddy = \"Todo\"\n", `"reddy"`},
		{"unknown section", "[trackr]\nkind = \"linear\"\n", `"trackr"`},
		{"key outside a section", "kind = \"linear\"\n", "outside"},
		{"not a key and value", "[tracker]\nkind\n", "line 2"},
		{"unclosed string", "[tracker]\nkind = \"linear\n", "line 2"},
		{"string where a list goes", "[tracker]\nkind = \"command\"\nteam = \"J\"\nprogram = \"/x\"\nargs = \"-v\"\n", "args"},
		{"list where a string goes", "[tracker]\nkind = [\"linear\"]\nteam = \"J\"\n", "kind"},
		{"repeated key", "[tracker]\nkind = \"linear\"\nkind = \"file\"\n", "twice"},
		{"setup without instructions or check", "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[[setup]]\nname = \"x\"\n", "instructions"},
		{"setup fix without check", "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[[setup]]\nname = \"x\"\ninstructions = \"y\"\nfix = \"z\"\n", "check"},
		{"blank status", "[tracker]\nkind = \"linear\"\nteam = \"J\"\ndone = \" \"\n", "done"},
		{"closed not a list", "[tracker]\nkind = \"linear\"\nteam = \"J\"\nclosed = \"WONT DO\"\n", "closed"},
		{"closed blank", "[tracker]\nkind = \"linear\"\nteam = \"J\"\nclosed = [\" \"]\n", "closed"},
		{"closed names a status afm moves to", "[tracker]\nkind = \"linear\"\nteam = \"J\"\nclosed = [\"Todo\"]\n", "closed"},
		{"ci reviews not a list", "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[ci]\nreviews = \"ai-review\"\n", "reviews"},
		{"ci unknown key", "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[ci]\nreview = [\"x\"]\n", `"review"`},
		{"ci blank review", "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[ci]\nreviews = [\" \"]\n", "blank"},
		{"approval drafts unknown", "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[approval]\ndrafts = \"sometimes\"\n", "sometimes"},
		{"approval unknown key", "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[approval]\nplans = \"auto\"\n", `"plans"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "pack.toml"), tt.toml)
			_, err := Load(dir)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load = %v, want an error mentioning %s", err, tt.want)
			}
		})
	}
}

func TestLoadReadsReviewChecks(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[ci]\n"+
		"reviews = [\"requirements-review / Claude requirements review\", \"ai-review / Claude review\"]\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []string{"requirements-review / Claude requirements review", "ai-review / Claude review"}
	if !slices.Equal(p.CI.Reviews, want) {
		t.Errorf("CI.Reviews = %q, want %q", p.CI.Reviews, want)
	}
}

func TestLoadReadsIgnoredChecks(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[ci]\nignore = [\"Vercel\", \"docs / preview\"]\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := []string{"Vercel", "docs / preview"}; !slices.Equal(p.CI.Ignore, want) {
		t.Errorf("CI.Ignore = %q, want %q", p.CI.Ignore, want)
	}
	writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[ci]\nignore = [\" \"]\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "ignore") {
		t.Errorf("Load = %v, want a blank ignored check refused", err)
	}
}

// a repo names the checks it runs only locally or by hand, each by
// its command as the run's checks are named, so builders run them through
// run_check and afm meets a criterion by that run, never waiting on GitHub.
func TestLoadReadsLocalOnlyChecks(t *testing.T) {
	dir := t.TempDir()
	head := "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[ci]\n"
	writeFile(t, filepath.Join(dir, FileName), head)
	p, err := Load(dir)
	if err != nil || p.CI.LocalOnly != nil {
		t.Fatalf("Load = %q, %v; want no local-only check when the key is absent", p.CI.LocalOnly, err)
	}
	writeFile(t, filepath.Join(dir, FileName), head+"local_only = [\"make e2e\"]\n")
	p, err = Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := []string{"make e2e"}; !slices.Equal(p.CI.LocalOnly, want) {
		t.Errorf("CI.LocalOnly = %q, want %q", p.CI.LocalOnly, want)
	}
	writeFile(t, filepath.Join(dir, FileName), head+"local_only = [\" \"]\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "local_only") {
		t.Errorf("Load = %v, want a blank local-only check refused", err)
	}
}

func TestLoadReadsHowARepoWithNoChecksIsTreated(t *testing.T) {
	dir := t.TempDir()
	head := "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[ci]\n"
	writeFile(t, filepath.Join(dir, FileName), head)
	p, err := Load(dir)
	if err != nil || p.CI.NoChecksGrace != 0 || p.CI.AllowNoChecks {
		t.Fatalf("Load = %+v, %v; want afm's grace and a repo without CI not allowed", p.CI, err)
	}
	writeFile(t, filepath.Join(dir, FileName), head+"no_checks_grace = \"20m\"\nallow_no_checks = true\n")
	if p, err = Load(dir); err != nil || p.CI.NoChecksGrace != 20*time.Minute || !p.CI.AllowNoChecks {
		t.Errorf("Load = %+v, %v; want a 20m grace and a repo without CI allowed", p.CI, err)
	}
	for body, want := range map[string]string{
		"no_checks_grace = \"soon\"\n": "no_checks_grace",
		"no_checks_grace = \"-1m\"\n":  "no_checks_grace",
		"allow_no_checks = \"yes\"\n":  "allow_no_checks",
	} {
		writeFile(t, filepath.Join(dir, FileName), head+body)
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Load(%q) = %v, want an error naming %s", body, err, want)
		}
	}
}

func TestLoadReadsDraftApproval(t *testing.T) {
	for body, want := range map[string]string{
		"":                                 "",
		"[approval]\ndrafts = \"human\"\n": ApprovalHuman,
		"[approval]\ndrafts = \"auto\"\n":  ApprovalAuto,
	} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"+body)
		p, err := Load(dir)
		if err != nil {
			t.Fatalf("Load %q: %v", body, err)
		}
		if p.Approval.Drafts != want {
			t.Errorf("%q: Approval.Drafts = %q, want %q", body, p.Approval.Drafts, want)
		}
	}
}

func TestLoadReadsReviewWaitReviewersAndWebhook(t *testing.T) {
	tests := []struct {
		body    string
		want    Review
		wantErr string
	}{
		{body: "", want: Review{}},
		{body: "[review]\nwait = \"90m\"\nreviewers = [\"ann\", \"org/backend\"]\nwebhook = \"https://hooks.slack.com/services/T/B/x\"\n",
			want: Review{Wait: 90 * time.Minute, Reviewers: []string{"ann", "org/backend"}, Webhook: "https://hooks.slack.com/services/T/B/x"}},
		{body: "[review]\nwait = \"soon\"\n", wantErr: "wait"},
		{body: "[review]\nwait = \"-1h\"\n", wantErr: "wait"},
		{body: "[review]\nwebhook = \"http://example.com/x\"\n", wantErr: "https"},
		{body: "[review]\nreviewers = [\" \"]\n", wantErr: "blank"},
		{body: "[review]\nwho = \"ann\"\n", wantErr: "unknown key"},
		{body: "[review]\nmerge_order = \"in_order\"\n", want: Review{MergeOrder: MergeInOrder}},
		{body: "[review]\nmerge_order = \"any\"\n", want: Review{MergeOrder: MergeAny}},
		{body: "[review]\nmerge_order = \"first\"\n", wantErr: "merge_order"},
		{body: "[review]\nupdate_branch = \"on_conflict\"\n", want: Review{UpdateBranch: UpdateOnConflict}},
		{body: "[review]\nupdate_branch = \"always\"\n", want: Review{UpdateBranch: UpdateAlways}},
		{body: "[review]\nupdate_branch = \"never\"\n", wantErr: "update_branch"},
		{body: "[review]\ngate_skill = \"team-review:branch-review --unattended\"\ngate_tools = [\"mcp__postgres-stage__query\", \"Skill\"]\n",
			want: Review{GateSkill: "team-review:branch-review --unattended", GateTools: []string{"mcp__postgres-stage__query", "Skill"}}},
		{body: "[review]\ngate_skill = \"--unattended\"\n", wantErr: "gate_skill"},
		{body: "[review]\ngate_skill = \"  \"\n", wantErr: "gate_skill"},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_tools = [\"Bash(go test *)\", \"Bash(git -C * pull --ff-only)\", \"mcp__pg__query\"]\n",
			want: Review{GateSkill: "rt:branch-review", GateTools: []string{"Bash(go test *)", "Bash(git -C * pull --ff-only)", "mcp__pg__query"}}},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_tools = [\"Bash(go -C * vet *)\", \"Bash(go -C * test *)\", \"Bash(go -C * build *)\", \"Bash(go -C * list *)\"]\n",
			want: Review{GateSkill: "rt:branch-review", GateTools: []string{"Bash(go -C * vet *)", "Bash(go -C * test *)", "Bash(go -C * build *)", "Bash(go -C * list *)"}}},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_tools = [\"Bash(go -C * generate *)\"]\n", wantErr: "go generate changes files"},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_tools = [\"Bash(git push *)\"]\n", wantErr: `"Bash(git push *)" is refused: git push`},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_tools = [\"Bash(go test * > out.txt)\"]\n", wantErr: "redirects"},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_tools = [\"Bash\"]\n", wantErr: "gate_tools"},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_tools = [\"Bash()\"]\n", wantErr: "gate_tools"},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_tools = [\"Read Write\"]\n", wantErr: "one tool per entry"},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_tools = [\"Write\"]\n", wantErr: "gate_tools"},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_tools = [\"Edit(src/**)\"]\n", wantErr: "gate_tools"},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_tools = [\"Read,Write\"]\n", wantErr: "gate_tools"},
		{body: "[review]\ngate_tools = [\"mcp__pg__query\"]\n", wantErr: "gate_skill"},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_may_skip = [\"round-memory write\", \"tickets.py\"]\ngate_must_run = [\"go test\", \"make test\"]\n",
			want: Review{GateSkill: "rt:branch-review", GateMaySkip: []string{"round-memory write", "tickets.py"}, GateMustRun: []string{"go test", "make test"}}},
		{body: "[review]\ngate_may_skip = [\"tickets.py\"]\n", wantErr: "gate_skill"},
		{body: "[review]\ngate_must_run = [\"go test\"]\n", wantErr: "gate_skill"},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_may_skip = [\" \"]\n", wantErr: "gate_may_skip has a blank entry"},
		{body: "[review]\ngate_skill = \"rt:branch-review\"\ngate_must_run = [\"\"]\n", wantErr: "gate_must_run has a blank entry"},
	}
	for _, tt := range tests {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"+tt.body)
		p, err := Load(dir)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%q: err = %v, want one about %s", tt.body, err, tt.wantErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("Load %q: %v", tt.body, err)
		}
		if p.Review.Wait != tt.want.Wait || !slices.Equal(p.Review.Reviewers, tt.want.Reviewers) || p.Review.Webhook != tt.want.Webhook ||
			p.Review.MergeOrder != tt.want.MergeOrder || p.Review.GateSkill != tt.want.GateSkill || !slices.Equal(p.Review.GateTools, tt.want.GateTools) ||
			!slices.Equal(p.Review.GateMaySkip, tt.want.GateMaySkip) || !slices.Equal(p.Review.GateMustRun, tt.want.GateMustRun) {
			t.Errorf("%q: Review = %+v, want %+v", tt.body, p.Review, tt.want)
		}
	}
}

func TestLoadReadsDiskThresholds(t *testing.T) {
	tests := []struct {
		body    string
		want    Disk
		wantErr string
	}{
		{body: "", want: Disk{}},
		{body: "[disk]\nhost_min_gb = 40\ndocker_min_gb = 30\nfloor_gb = 8\n", want: Disk{HostMinGB: 40, DockerMinGB: 30, FloorGB: 8}},
		{body: "[disk]\nfloor_gb = 3\n", want: Disk{FloorGB: 3}},
		{body: "[disk]\nhost_min_gb = \"lots\"\n", wantErr: "host_min_gb"},
		{body: "[disk]\nfloor_gb = 30\n", wantErr: "floor_gb"},
		{body: "[disk]\nfree = 1\n", wantErr: "unknown key"},
	}
	for _, tt := range tests {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"+tt.body)
		p, err := Load(dir)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%q: err = %v, want one about %s", tt.body, err, tt.wantErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("Load %q: %v", tt.body, err)
		}
		if p.Disk != tt.want {
			t.Errorf("%q: Disk = %+v, want %+v", tt.body, p.Disk, tt.want)
		}
	}
}

// The guide's example is what an operator copies, so it must load.
func TestReadmeExampleLoads(t *testing.T) {
	raw, err := os.ReadFile("../../docs/guide.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(raw), "\n## Packs\n")
	if !ok {
		t.Fatal("the guide has no ## Packs section")
	}
	_, example, ok := strings.Cut(section, "```toml\n")
	if !ok {
		t.Fatal("the guide's Packs section has no toml example")
	}
	example, _, _ = strings.Cut(example, "```")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), example)
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("the guide's example pack does not load: %v", err)
	}
	if p.Tracker.Kind != KindCommand || p.Statuses.Review != "Code Review" || len(p.Setup) != 2 || p.Setup[1].Fix != "brew install jq" ||
		p.Git.BranchName("J-7", "fix(unlock): Unlock keeps badge") != "fix/J-7-unlock-keeps-badge" ||
		p.Git.PRTitle("J-7", "fix(unlock): Unlock keeps badge") != "fix(unlock): J-7 Unlock keeps badge" {
		t.Errorf("the guide's example loaded as %+v", p)
	}
}

func TestLoadWithoutPackFile(t *testing.T) {
	if _, err := Load(t.TempDir()); err == nil || !strings.Contains(err.Error(), "pack.toml") {
		t.Errorf("Load of a directory without pack.toml = %v, want an error naming pack.toml", err)
	}
}

func TestRuleText(t *testing.T) {
	p := Pack{Rules: []Rule{{Name: "a.md", Text: "Test first."}, {Name: "b.md", Text: "Short commits."}}}
	if got, want := p.RuleText(), "Test first.\n\nShort commits."; got != want {
		t.Errorf("RuleText = %q, want %q", got, want)
	}
	if got := Default().RuleText(); got != "" {
		t.Errorf("RuleText with no rules = %q, want empty", got)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// A pack may link to a plugin checkout or a shared rule rather than copy it.
func TestLoadFollowsSymlinks(t *testing.T) {
	dir, elsewhere := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n")
	writeFile(t, filepath.Join(elsewhere, "checkout", "plugin.json"), "{}")
	writeFile(t, filepath.Join(elsewhere, "notes.md"), "not a plugin")
	writeFile(t, filepath.Join(elsewhere, "shared.md"), "\nShared rule.\n")
	writeFile(t, filepath.Join(elsewhere, "ruledir", "x.md"), "inside a directory")
	symlink(t, filepath.Join(elsewhere, "checkout"), filepath.Join(dir, "plugins", "linked"))
	symlink(t, filepath.Join(elsewhere, "notes.md"), filepath.Join(dir, "plugins", "notes.md"))
	symlink(t, filepath.Join(elsewhere, "shared.md"), filepath.Join(dir, "rules", "shared.md"))
	symlink(t, filepath.Join(elsewhere, "ruledir"), filepath.Join(dir, "rules", "ruledir"))

	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	abs, _ := filepath.Abs(dir)
	if want := []string{filepath.Join(abs, "plugins", "linked")}; !reflect.DeepEqual(p.PluginDirs, want) {
		t.Errorf("PluginDirs = %v, want %v (the link's own path)", p.PluginDirs, want)
	}
	if want := []Rule{{Name: "shared.md", Text: "Shared rule."}}; !reflect.DeepEqual(p.Rules, want) {
		t.Errorf("Rules = %+v, want %+v", p.Rules, want)
	}
}

// An editor's swap file, .DS_Store or an empty placeholder is not a rule.
func TestLoadSkipsHiddenAndEmptyRules(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n")
	writeFile(t, filepath.Join(dir, "rules", ".DS_Store"), "binary junk")
	writeFile(t, filepath.Join(dir, "rules", ".tests.md.swp"), "swap")
	writeFile(t, filepath.Join(dir, "rules", "empty.md"), "")
	writeFile(t, filepath.Join(dir, "rules", "blank.md"), " \n\n")
	writeFile(t, filepath.Join(dir, "rules", "tests.md"), "Test first.\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := []Rule{{Name: "tests.md", Text: "Test first."}}; !reflect.DeepEqual(p.Rules, want) {
		t.Errorf("Rules = %+v, want %+v", p.Rules, want)
	}
}

// Rules go to each agent as one command-line argument, which the system
// caps, so a pack whose rules would not fit is refused when it loads.
func TestLoadRefusesRulesTooLargeForAnAgent(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n")
	writeFile(t, filepath.Join(dir, "rules", "a.md"), strings.Repeat("a", MaxRuleBytes/2))
	writeFile(t, filepath.Join(dir, "rules", "b.md"), strings.Repeat("b", MaxRuleBytes/2))
	_, err := Load(dir)
	size := strconv.Itoa(MaxRuleBytes + 2) // the two texts and the blank line between
	if err == nil || !strings.Contains(err.Error(), size) || !strings.Contains(err.Error(), strconv.Itoa(MaxRuleBytes)) {
		t.Errorf("Load = %v, want a refusal naming the size %s and the limit %d", err, size, MaxRuleBytes)
	}
	writeFile(t, filepath.Join(dir, "rules", "b.md"), strings.Repeat("b", MaxRuleBytes/2-2))
	if _, err := Load(dir); err != nil {
		t.Errorf("Load of rules exactly at the limit = %v, want it loaded", err)
	}
}

func TestLoadReadsListsHoweverSpaced(t *testing.T) {
	tests := []struct {
		name, args string
		want       []string
	}{
		{"one line", `args = ["a", "b"]`, []string{"a", "b"}},
		{"no spaces", "args=[\n\"a\",\n\"b\"\n]", []string{"a", "b"}},
		{"extra spaces", "args   =   [\n  \"a\",   # first\n  \"b\",\n]", []string{"a", "b"}},
		{"tab before the bracket", "args =\t[ \"a\",\n\"b\" ]", []string{"a", "b"}},
		{"bracket inside a string", "args = [\"x]\",\n\"y\"]", []string{"x]", "y"}},
		{"empty", "args = []", []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"command\"\nprogram = \"/x\"\n"+tt.args+"\nteam = \"J\"\n")
			p, err := Load(dir)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if !reflect.DeepEqual(p.Tracker.Args, tt.want) || p.Tracker.Team != "J" {
				t.Errorf("args = %q, team = %q; want %q and J", p.Tracker.Args, p.Tracker.Team, tt.want)
			}
		})
	}
}

// A string holding "= [" is a string, not the start of a list, so the keys
// after it are still read.
func TestLoadStringWithListLookDoesNotSwallowLines(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"linear\"\nproject = \"a = [b\"\nteam = \"J\"\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if p.Tracker.Project != "a = [b" || p.Tracker.Team != "J" {
		t.Errorf("tracker = %+v, want project %q and team J", p.Tracker, "a = [b")
	}
}

func TestLoadRefusesAnUnclosedList(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"command\"\nprogram = \"/x\"\nteam = \"J\"\nargs = [\n\"a\",\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "line 5") || !strings.Contains(err.Error(), "unclosed") {
		t.Errorf("Load = %v, want an unclosed list named at line 5", err)
	}
}

// The file tracker keys tickets by prefix and refuses any other team.
func TestLoadRefusesAFileTeamOtherThanItsPrefix(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"file\"\ndir = \"t\"\nprefix = \"T\"\nteam = \"Eng\"\n")
	_, err := Load(dir)
	if err == nil || !strings.Contains(err.Error(), `team "Eng"`) || !strings.Contains(err.Error(), `prefix "T"`) {
		t.Errorf("Load = %v, want a refusal saying team must equal prefix", err)
	}
}

func TestLoadRefusesBrokenSymlinks(t *testing.T) {
	for _, sub := range []string{"plugins", "rules"} {
		t.Run(sub, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n")
			symlink(t, filepath.Join(dir, "gone"), filepath.Join(dir, sub, "broken"))
			_, err := Load(dir)
			if err == nil || !strings.Contains(err.Error(), filepath.Join(sub, "broken")) {
				t.Errorf("Load = %v, want an error naming %s/broken", err, sub)
			}
		})
	}
}
