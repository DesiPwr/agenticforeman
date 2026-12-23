package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// Project is a named set of run options: a repository with its pack, base
// branch, checks and the rest. A run or plan that names it takes its options
// for every one the call leaves out. Its settings are the options a person
// may change while its runs build (Settings).
type Project struct {
	Name      string     `json:"name"`
	Pack      string     `json:"pack,omitempty"` // the pack directory its runs use; empty for the server's
	Options   RunOptions `json:"options"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	UpdatedBy string     `json:"updated_by,omitempty"` // who last changed its settings
	Version   int64      `json:"version"`              // 1 when created; one more for each settings change kept
	// Repos are its own repo then Options.OtherRepos, filled in each time
	// it is sent; a project sent to be kept may leave them out.
	Repos []RepoOptions `json:"repos"`
}

// ProjectChange is one kept settings change of a project: who changed which
// settings from what to what, and when.
type ProjectChange struct {
	ID      int64           `json:"id"`
	Project string          `json:"project"`
	By      string          `json:"by"`
	Changes []SettingChange `json:"changes"`
	At      time.Time       `json:"at"`
}

// projectName keeps names safe in a URL path and a file name.
var projectName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// checkReview refuses how a project chases its waiting pull requests when
// no run could use it, as a *FieldError.
func checkReview(o RunOptions) error {
	if err := pack.CheckWebhook(o.Webhook); err != nil {
		return fieldErr("webhook", err.Error())
	}
	if err := pack.CheckMergeOrder(o.MergeOrder); err != nil {
		return fieldErr("merge_order", err.Error())
	}
	if o.ReviewWait < 0 {
		return fieldErr("review_wait", "must not be negative; 0 keeps the pack's, else two hours")
	}
	return nil
}

// Prepare fills in the settings a new project left out with their defaults
// and drops what is the server's own (its store and build), then refuses a
// project no run could start from. Each error is a *FieldError.
func (p Project) Prepare() (Project, error) {
	if !projectName.MatchString(p.Name) {
		return Project{}, fieldErr("name", "must be 1 to 64 letters, digits, dots, dashes or underscores, starting with a letter or digit")
	}
	if strings.TrimSpace(p.Options.GitHubRepo) == "" {
		return Project{}, fieldErr("github_repo", "is required")
	}
	if strings.TrimSpace(p.Options.Repo) == "" {
		return Project{}, fieldErr("repo", "is required")
	}
	for _, b := range []struct {
		field string
		on    bool
	}{{"allow_dev_build", p.Options.AllowDevBuild}, {"auto_approve_plan", p.Options.AutoApprovePlan}} {
		if b.on {
			reason, _ := runOnly(b.field)
			return Project{}, fieldErr(b.field, reason)
		}
	}
	if err := CheckBuilderAllow(p.Options.BuilderAllow); err != nil {
		return Project{}, fieldErr("builder_allow", err.Error())
	}
	if err := checkOtherRepos(p.Options.GitHubRepo, p.Options.OtherRepos); err != nil {
		return Project{}, fieldErr("other_repos", err.Error())
	}
	if err := checkReview(p.Options); err != nil {
		return Project{}, err
	}
	// The pack is the project's own field, so its options name none.
	p.Options.Store, p.Options.Version, p.Options.ProjectName, p.Options.Pack = "", "", "", ""
	s := p.Options.Settings()
	d := DefaultSettings()
	for _, f := range []struct{ v, def *Duration }{{&s.TurnTimeout, &d.TurnTimeout}, {&s.CheckTimeout, &d.CheckTimeout}, {&s.Poll, &d.Poll}} {
		if *f.v == 0 {
			*f.v = *f.def
		}
	}
	if s.UsageMax == 0 {
		s.UsageMax = d.UsageMax
	}
	if err := s.Validate(); err != nil {
		return Project{}, err
	}
	p.Options = p.Options.WithSettings(s)
	return p, nil
}

// runOnly says why an option may only be set on a run, by the person
// starting it, and never kept in a project: each bypasses one of afm's
// rules, so every run from the project would bypass it unasked.
func runOnly(field string) (string, bool) {
	switch field {
	case "allow_dev_build":
		return "cannot be kept in a project: afm runs from a tagged release, and only the person starting a run " +
			"may allow a development build, on the run itself (--allow-dev-build)", true
	case "auto_approve_plan":
		return "cannot be kept in a project: a person approves the plan, and only the person starting a run " +
			"may build without that, on the run itself (--auto-approve-plan)", true
	}
	return "", false
}

// withDefaultRounds gives a project whose body leaves out review_rounds the
// command line's default. Zero is a real value (no fix rounds), so only a
// body without it, not one giving zero, takes the default.
func (p Project) withDefaultRounds(body []byte) (Project, error) {
	var raw struct{ Options json.RawMessage }
	if err := json.Unmarshal(body, &raw); err != nil {
		return Project{}, fmt.Errorf("read request: %w: %w", err, ErrInvalid)
	}
	given, err := givenFields(p.Options, raw.Options)
	if err != nil {
		return Project{}, err
	}
	if !given["ReviewRounds"] {
		p.Options.ReviewRounds = DefaultSettings().ReviewRounds
	}
	return p, nil
}

// WithProject fills in every option the request did not give (given names
// the fields it did) with the project's, so a run can set a number back to
// zero or turn off what the project has on. The options that bypass afm's
// rules are never taken from a project, even one kept before projects
// refused them.
func (o RunOptions) WithProject(p Project, given map[string]bool) RunOptions {
	dst := reflect.ValueOf(&o).Elem()
	src := reflect.ValueOf(p.Options)
	for i := range dst.NumField() {
		switch name := dst.Type().Field(i).Name; {
		case given[name], name == "AllowDevBuild", name == "AutoApprovePlan":
		default:
			dst.Field(i).Set(src.Field(i))
		}
	}
	if o.Pack == "" {
		o.Pack = p.Pack
	}
	// Checks the project gives are read from it again when the run
	// continues; those the request gives are the run's own.
	o.ChecksFilled, o.StackChecksFilled = !given["Checks"], !given["StackChecks"]
	o.CheckTimeoutGiven = given["CheckTimeout"]
	took := p.Options.Settings()
	o.ProjectSettings = &took
	// A project's usage_max of 0 is the default, which a run needs as a
	// number; a run that gives its own keeps it, 0 included.
	if !given["UsageMax"] && o.UsageMax == 0 {
		o.UsageMax = DefaultSettings().UsageMax
	}
	return o
}

// givenFields names the fields of v's struct type that a JSON object
// gives. Keys match field names in any case, as encoding/json reads them.
func givenFields(v any, body []byte) (map[string]bool, error) {
	var keys map[string]json.RawMessage
	if len(strings.TrimSpace(string(body))) == 0 {
		return map[string]bool{}, nil
	}
	if err := json.Unmarshal(body, &keys); err != nil {
		return nil, fmt.Errorf("read request: %w: %w", err, ErrInvalid)
	}
	given := map[string]bool{}
	t := reflect.TypeOf(v)
	for i := range t.NumField() {
		name := t.Field(i).Name
		for k := range keys {
			if strings.EqualFold(k, name) {
				given[name] = true
			}
		}
	}
	return given, nil
}

// sent is what a client sends to start a run. A run naming a project sends
// only the options it gives (those in Given or not at their zero value),
// so the project fills in the rest.
func (o RunOptions) sent() (any, error) {
	if o.ProjectName == "" {
		return o, nil
	}
	b, err := json.Marshal(o)
	if err != nil {
		return nil, fmt.Errorf("encode run options: %w", err)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, fmt.Errorf("encode run options: %w", err)
	}
	v := reflect.ValueOf(o)
	for i := range v.NumField() {
		name := v.Type().Field(i).Name
		if v.Field(i).IsZero() && !slices.Contains(o.Given, name) {
			delete(all, name)
		}
	}
	return all, nil
}

// WithProject fills in the plan options o leaves out with the project's.
// The architect's time cap is not a builder's, so it is not taken.
func (o PlanOptions) WithProject(p Project) PlanOptions {
	r := p.Options
	fill := func(dst *string, v string) {
		if *dst == "" {
			*dst = v
		}
	}
	fill(&o.Pack, p.Pack)
	fill(&o.Project, r.Project)
	fill(&o.Team, r.Team)
	fill(&o.GitHubRepo, r.GitHubRepo)
	fill(&o.ReadyState, r.ReadyState)
	fill(&o.Repo, r.Repo)
	fill(&o.RepoName, r.RepoName)
	fill(&o.RepoDescription, r.RepoDescription)
	fill(&o.RepoStack, r.RepoStack)
	fill(&o.Model, r.Model)
	fill(&o.Base, r.Base)
	fill(&o.Remote, r.Remote)
	// A project's usage_max of 0 is the default, as it is for a run.
	o.UsageMax = cmp.Or(o.UsageMax, r.UsageMax, DefaultSettings().UsageMax)
	if o.BuilderAllow == nil {
		o.BuilderAllow = r.BuilderAllow
	}
	if o.OtherRepos == nil {
		o.OtherRepos = r.OtherRepos
	}
	return o
}

// Settings are the options of a project a person may change while its runs
// build; a change applies from the run's next scaler tick. A pool size or
// cap of zero takes the pack's, else afm's default.
type Settings struct {
	Builders     int      `json:"builders"`
	QA           int      `json:"qa"`
	Reviewers    int      `json:"reviewers"`
	MaxAgents    int      `json:"max_agents"`
	MaxSandbox   int      `json:"max_sandbox"`
	TurnTimeout  Duration `json:"turn_timeout"`
	CheckTimeout Duration `json:"check_timeout"`
	ReviewRounds int      `json:"review_rounds"`
	Poll         Duration `json:"poll"`
	// UsageMax is the plan usage (0 to 1) at which no new agent starts;
	// WeeklyCap the weekly usage that stops the run. Zero is afm's default
	// for each (0.8 and 0.95).
	UsageMax  float64 `json:"usage_max"`
	WeeklyCap float64 `json:"weekly_cap"`
	// LoadCap is the 5-minute load average at which no new ticket starts
	// (zero: the number of CPUs); MemoryFloorMB the MiB that must stay
	// available after a new sandbox (zero: 1024); CPUIdleFloor the percent
	// of CPU idle under which no new ticket starts, in place of the load
	// cap (zero: the platform's default, unless CPUIdleFloorOff or LoadCap
	// is set).
	LoadCap       float64 `json:"load_cap"`
	MemoryFloorMB int     `json:"memory_floor_mb"`
	CPUIdleFloor  float64 `json:"cpu_idle_floor"`
	// CPUIdleFloorOff is set when the floor was turned off.
	CPUIdleFloorOff bool `json:"cpu_idle_floor_off"`
	// CPUIdleFloorDefault is set only in an answer, by InForce: the floor
	// shown is the platform's default.
	CPUIdleFloorDefault bool `json:"cpu_idle_floor_default"`
	// CheckRepeatMax is the most times one run_check may run its test
	// (zero: afm's default, 20).
	CheckRepeatMax int `json:"check_repeat_max"`
}

// InForce is s as a person is shown it on goos: the CPU idle floor its
// runs hold to, and whether that is the default.
func (s Settings) InForce(goos string) Settings {
	s.CPUIdleFloor, s.CPUIdleFloorDefault = capacity.IdleFloor(goos, s.CPUIdleFloor, s.CPUIdleFloorOff, s.LoadCap)
	return s
}

// DefaultSettings are afm start's defaults.
func DefaultSettings() Settings {
	return Settings{TurnTimeout: Duration(90 * time.Minute), CheckTimeout: Duration(30 * time.Minute), ReviewRounds: 2,
		Poll: Duration(time.Minute), MaxSandbox: 4, UsageMax: 0.8}
}

// minAgents is the least max_agents can be: the architect, a builder, and
// one QA and reviewer agent.
const minAgents = 4

// Validate refuses a setting no run could use, naming it. The error is a
// *FieldError.
func (s Settings) Validate() error {
	for _, n := range []struct {
		field string
		v     int
	}{{"builders", s.Builders}, {"qa", s.QA}, {"reviewers", s.Reviewers}, {"max_agents", s.MaxAgents},
		{"max_sandbox", s.MaxSandbox}, {"review_rounds", s.ReviewRounds}, {"memory_floor_mb", s.MemoryFloorMB},
		{"check_repeat_max", s.CheckRepeatMax}} {
		if n.v < 0 {
			return fieldErr(n.field, fmt.Sprintf("must not be negative, not %d", n.v))
		}
	}
	if s.MaxAgents != 0 && s.MaxAgents < minAgents {
		return fieldErr("max_agents", fmt.Sprintf("must be at least %d (the architect, a builder, QA and a reviewer) or 0 for the default, not %d",
			minAgents, s.MaxAgents))
	}
	for _, u := range []struct {
		field string
		v     float64
	}{{"usage_max", s.UsageMax}, {"weekly_cap", s.WeeklyCap}} {
		if u.v < 0 || u.v > 1 {
			return fieldErr(u.field, fmt.Sprintf("must be from 0 to 1, 0 for the default, not %v", u.v))
		}
	}
	if s.LoadCap < 0 {
		return fieldErr("load_cap", fmt.Sprintf("must not be negative, not %v; 0 is the number of CPUs", s.LoadCap))
	}
	if s.CPUIdleFloor < 0 || s.CPUIdleFloor > 100 {
		return fieldErr("cpu_idle_floor", fmt.Sprintf("must be from 0 to 100 percent, 0 for off, not %v", s.CPUIdleFloor))
	}
	for _, d := range []struct {
		field string
		v     Duration
	}{{"turn_timeout", s.TurnTimeout}, {"check_timeout", s.CheckTimeout}, {"poll", s.Poll}} {
		if d.v <= 0 {
			return fieldErr(d.field, fmt.Sprintf("must be more than zero, not %s", time.Duration(d.v)))
		}
	}
	return nil
}

// Settings are the options' settings.
func (o RunOptions) Settings() Settings {
	return Settings{Builders: o.Builders, QA: o.QA, Reviewers: o.Reviewers, MaxAgents: o.MaxAgents, MaxSandbox: o.MaxSandbox,
		TurnTimeout: Duration(o.TimeCap), CheckTimeout: Duration(o.CheckTimeout), ReviewRounds: o.ReviewRounds, Poll: Duration(o.Poll),
		UsageMax: o.UsageMax, WeeklyCap: o.WeeklyCap, LoadCap: o.LoadCap, MemoryFloorMB: o.MemoryFloorMB, CPUIdleFloor: o.CPUIdleFloor,
		CPUIdleFloorOff: o.CPUIdleFloorOff, CheckRepeatMax: o.CheckRepeatMax}
}

// WithSettings returns o with s in place of its settings.
func (o RunOptions) WithSettings(s Settings) RunOptions {
	o.Builders, o.QA, o.Reviewers, o.MaxAgents, o.MaxSandbox = s.Builders, s.QA, s.Reviewers, s.MaxAgents, s.MaxSandbox
	o.TimeCap, o.CheckTimeout, o.ReviewRounds, o.Poll = time.Duration(s.TurnTimeout), time.Duration(s.CheckTimeout), s.ReviewRounds, time.Duration(s.Poll)
	o.UsageMax, o.WeeklyCap = s.UsageMax, s.WeeklyCap
	o.LoadCap, o.MemoryFloorMB, o.CPUIdleFloor = s.LoadCap, s.MemoryFloorMB, s.CPUIdleFloor
	o.CPUIdleFloorOff, o.CheckRepeatMax = s.CPUIdleFloorOff, s.CheckRepeatMax
	return o
}

// SettingChange is one setting a person changed, with its values as text.
type SettingChange struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// Changes lists the settings that differ from s to t, in the order Settings
// declares them.
func (s Settings) Changes(t Settings) []SettingChange {
	var out []SettingChange
	a, b := reflect.ValueOf(s), reflect.ValueOf(t)
	for i := range a.NumField() {
		if a.Field(i).Equal(b.Field(i)) {
			continue
		}
		name, _, _ := strings.Cut(a.Type().Field(i).Tag.Get("json"), ",")
		out = append(out, SettingChange{Field: name, From: fmt.Sprint(a.Field(i).Interface()), To: fmt.Sprint(b.Field(i).Interface())})
	}
	return out
}

// Overlay returns s with every setting that differs from was to now taken
// from now. A run started with a flag on top of its project keeps that flag
// until a person changes that same setting.
func (s Settings) Overlay(was, now Settings) Settings {
	out := reflect.ValueOf(&s).Elem()
	a, b := reflect.ValueOf(was), reflect.ValueOf(now)
	for i := range a.NumField() {
		if !a.Field(i).Equal(b.Field(i)) {
			out.Field(i).Set(b.Field(i))
		}
	}
	return s
}

// EventSettingsChanged is recorded in each run a settings change reaches. Its
// subject is the project and its body a SettingsChanged.
const EventSettingsChanged = "settings_changed"

// SettingsChanged is who changed which of a project's settings.
type SettingsChanged struct {
	Project string          `json:"project"`
	By      string          `json:"by"`
	Changes []SettingChange `json:"changes"`
}

// applyUpdate sets the fields body names on s, refusing any that is not a
// setting or whose value is not one. Fields it does not name keep their
// values, so a caller sends only what it changes. "by" names who changes
// them, and is required.
func applyUpdate(s Settings, body []byte) (Settings, string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return Settings{}, "", fmt.Errorf("read request: %w: %w", err, ErrInvalid)
	}
	by, err := takeBy(fields, "settings")
	if err != nil {
		return Settings{}, "", err
	}
	targets := s.fields()
	_, floorNamed := fields["cpu_idle_floor"]
	_, offNamed := fields["cpu_idle_floor_off"]
	// Sorted, so the first refusal is the same on every call.
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		t, ok := targets[name]
		if reason, never := runOnly(name); never {
			return Settings{}, "", fieldErr(name, reason)
		}
		if !ok {
			return Settings{}, "", fieldErr(name, "is not a setting")
		}
		if err := json.Unmarshal(fields[name], t); err != nil {
			return Settings{}, "", fieldErr(name, valueReason(t, err))
		}
	}
	// Naming a floor of zero turns it off, unless the same change says
	// whether it is off.
	if floorNamed && !offNamed {
		s.CPUIdleFloorOff = s.CPUIdleFloor == 0
	}
	return s, by, s.Validate()
}

// fields points at each setting by its JSON name.
func (s *Settings) fields() map[string]any {
	return map[string]any{
		"builders": &s.Builders, "qa": &s.QA, "reviewers": &s.Reviewers, "max_agents": &s.MaxAgents,
		"max_sandbox": &s.MaxSandbox, "turn_timeout": &s.TurnTimeout, "check_timeout": &s.CheckTimeout,
		"review_rounds": &s.ReviewRounds, "poll": &s.Poll, "usage_max": &s.UsageMax, "weekly_cap": &s.WeeklyCap,
		"load_cap": &s.LoadCap, "memory_floor_mb": &s.MemoryFloorMB, "cpu_idle_floor": &s.CPUIdleFloor,
		"check_repeat_max": &s.CheckRepeatMax, "cpu_idle_floor_off": &s.CPUIdleFloorOff,
	}
}

func valueReason(target any, err error) string {
	switch target.(type) {
	case *Duration:
		return err.Error()
	case *float64:
		return "must be a number"
	case *bool:
		return "must be true or false"
	}
	return "must be a whole number"
}

// Duration is a time.Duration written in JSON as text, such as "1h30m0s",
// so a person reads and writes it as afm's flags take it.
type Duration time.Duration

func (d Duration) String() string { return time.Duration(d).String() }

// MarshalJSON writes the duration as text.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String()) //nolint:wrapcheck // a string always encodes
}

// UnmarshalJSON reads a duration written as text, such as "45m".
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("must be a duration written as text, such as \"45m\", not %s", b)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("must be a duration such as \"45m\", not %q", s)
	}
	*d = Duration(v)
	return nil
}

// FieldError is a refused value: which field, and why. It wraps
// ErrInvalid, so the server answers 400 with both.
type FieldError struct {
	Field  string
	Reason string
}

func (e *FieldError) Error() string { return e.Field + " " + e.Reason }

// Unwrap makes a FieldError an ErrInvalid.
func (e *FieldError) Unwrap() error { return ErrInvalid }

func fieldErr(field, reason string) error { return &FieldError{Field: field, Reason: reason} }

// AsFieldError returns err's FieldError, if it has one.
func AsFieldError(err error) (*FieldError, bool) {
	var fe *FieldError
	ok := errors.As(err, &fe)
	return fe, ok
}

// AgentSession is one agent session on a ticket: its role, when it started
// and last did anything, its turns and what they used.
type AgentSession struct {
	Session   string    `json:"session"`
	RunID     int64     `json:"run_id"`
	Ticket    string    `json:"ticket"`
	Role      string    `json:"role"`
	Runtime   string    `json:"runtime"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	// Running is set while the session has a turn running; EndedAt is then
	// its last activity so far, not its end.
	Running bool  `json:"running"`
	Turns   int   `json:"turns"`
	Usage   Usage `json:"usage"`
}

// Page asks for the records after an ID, at most Limit of them. A zero
// Limit is DefaultPageLimit.
type Page struct {
	After int64
	Limit int
}

// Page sizes.
const (
	DefaultPageLimit = 100
	MaxPageLimit     = 1000
)

// OutputItem is one thing an agent's session did, as recorded: text it
// wrote (text), a tool it called with the call's input (tool_use), or the
// end of a turn with its final text (turn_end).
type OutputItem struct {
	ID      int64           `json:"id"`
	Kind    string          `json:"kind"`
	Text    string          `json:"text,omitempty"`
	Tool    string          `json:"tool,omitempty"`
	Input   json.RawMessage `json:"input,omitempty"`
	IsError bool            `json:"is_error,omitempty"`
	At      time.Time       `json:"at"`
}

// OutputPage is a page of a session's output. Next is the After to ask for
// the next page with, and More says there is one already.
type OutputPage struct {
	Session string       `json:"session"`
	Items   []OutputItem `json:"items"`
	Next    int64        `json:"next"`
	More    bool         `json:"more"`
}

// LogLine is one line the server logged about a run.
type LogLine struct {
	ID      int64             `json:"id"`
	RunID   int64             `json:"run_id"`
	Level   string            `json:"level"`
	Time    time.Time         `json:"time"`
	Message string            `json:"message"`
	Attrs   map[string]string `json:"attrs,omitempty"`
}

// LogFilter narrows a run's log: Level to lines at that level or louder
// (DEBUG, INFO, WARN or ERROR), Ticket to lines about that ticket. Empty
// keeps every line.
type LogFilter struct {
	Level  string
	Ticket string
}

// LogLevels are the levels a LogFilter can name, quietest first.
var LogLevels = []string{"DEBUG", "INFO", "WARN", "ERROR"}

// ParseLogFilter reads level and ticket from a query. A level is any case
// of one of LogLevels; any other is refused.
func ParseLogFilter(q url.Values) (LogFilter, error) {
	f := LogFilter{Level: strings.ToUpper(q.Get("level")), Ticket: q.Get("ticket")}
	if f.Level != "" && !slices.Contains(LogLevels, f.Level) {
		return LogFilter{}, fieldErr("level", fmt.Sprintf("must be one of %s, not %q", strings.Join(LogLevels, ", "), q.Get("level")))
	}
	return f, nil
}

func (f LogFilter) query(q url.Values) url.Values {
	if f.Level != "" {
		q.Set("level", f.Level)
	}
	if f.Ticket != "" {
		q.Set("ticket", f.Ticket)
	}
	return q
}

// LogPage is a page of a run's log, paged as OutputPage is.
type LogPage struct {
	RunID int64     `json:"run_id"`
	Lines []LogLine `json:"lines"`
	Next  int64     `json:"next"`
	More  bool      `json:"more"`
}
