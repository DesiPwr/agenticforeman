package plan

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ErrNeedsPerson means the architect's reply could not be used twice running,
// so the question was filed for a person instead of guessed at.
var ErrNeedsPerson = errors.New("the architect could not decide; a person was asked")

// Runner starts agent turns. *runtime.Driver is one. The architect only ever
// starts turns: each decision is a fresh session, so nothing grows over a
// night.
type Runner interface {
	Start(ctx context.Context, req runtime.Request) (runtime.Result, error)
}

// Records are the hub's records the architect reads and writes. *store.Store
// is one.
type Records interface {
	ListDecisions(ctx context.Context, runID int64) ([]store.Decision, error)
	RecordDecision(ctx context.Context, d store.Decision) (store.Decision, error)
	ListLeases(ctx context.Context, runID int64) ([]store.Lease, error)
	ListTickets(ctx context.Context, runID int64) ([]store.Ticket, error)
	ListSurfaces(ctx context.Context, runID int64) ([]store.Surface, error)
	FrozenContract(ctx context.Context, runID int64, surface string) (store.ContractVersion, error)
	AppendEvent(ctx context.Context, e store.Event) (store.Event, error)
	// For decisions during a run: reading what the architect's hub tools
	// did, refusing what it left undecided, and telling the builder.
	ListContractVersions(ctx context.Context, runID int64, surface string) ([]store.ContractVersion, error)
	RefuseContract(ctx context.Context, runID int64, surface string, version int, reason string) error
	SetLeaseState(ctx context.Context, runID, id int64, state, reason string) error
	WaitingLeases(ctx context.Context, runID int64) ([]store.LeaseWait, error)
	SendMessage(ctx context.Context, m store.Message) (store.Message, error)
	ContractChangeByID(ctx context.Context, runID, id int64) (store.ContractChange, error)
	DecideContractChange(ctx context.Context, runID, id int64, state, decision string, toVersion int) error
	// For naming a surface in events as the run shows it.
	ShowSurface(ctx context.Context, runID int64, repo, name string) (string, error)
	// For counting the tickets a split filed through ticket_request.
	ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error)
	// For reading how the architect settled a builder's question: its
	// answer to the builder, or a person decision on the ticket.
	ListMessages(ctx context.Context, runID int64) ([]store.Message, error)
	TicketPersonDecisions(ctx context.Context, key string) ([]store.PersonDecision, error)
	// For filing a question that holds a ticket as a decision.
	FilePersonDecision(ctx context.Context, d store.PersonDecision) (store.PersonDecision, error)
	PersonDecisionByID(ctx context.Context, id int64) (store.PersonDecision, error)
	AnswerPersonDecision(ctx context.Context, id int64, option int, note, by string) (store.PersonDecision, error)
}

// ArchitectConfig sets up the architect for one run. Dir is the repo it
// reads; AddDirs are the run's other repos, which every turn may read too;
// Args are runtime flags for its turns; Owner is the person its questions
// go to.
type ArchitectConfig struct {
	RunID   int64
	Dir     string
	AddDirs []string
	Args    []string
	Owner   string
}

// Architect makes the run's judgment calls, one fresh turn per decision, and
// records each with its reason.
type Architect struct {
	rt  Runner
	rec Records
	cfg ArchitectConfig
}

// NewArchitect returns the architect for one run.
func NewArchitect(rt Runner, rec Records, cfg ArchitectConfig) (*Architect, error) {
	if cfg.RunID <= 0 {
		return nil, errors.New("architect: a run is required")
	}
	return &Architect{rt: rt, rec: rec, cfg: cfg}, nil
}

// Choice is one thing a question asks, and the options the reply may give.
type Choice struct {
	Name    string
	Options []string
}

// Question is one decision put to the architect. Context is what it needs to
// know beyond the hub's state; Tickets are the tickets the decision affects.
// BuildsOnFrom, when set, is the other planned tickets the reply may name as
// ones this ticket builds on. Holds, when set, is the one ticket planning
// holds out of the plan while a person answers it.
type Question struct {
	Text         string
	Context      string
	Tickets      []string
	Choices      []Choice
	BuildsOnFrom []string
	Holds        string
	// FilesFor are the choices for which the reply may name the repo files
	// the ticket will change, the evidence that it changes a surface.
	FilesFor []string
}

// Answer is the architect's decision on a question, as recorded. BuildsOn
// is the offered tickets it named, if any; Files the files it named for a
// choice in FilesFor.
type Answer struct {
	Choices  map[string]string
	BuildsOn []string
	Files    map[string][]string
	Reason   string
	Decision store.Decision
}

// Decide puts q to the architect and records its decision.
func (a *Architect) Decide(ctx context.Context, q Question) (Answer, error) {
	var got choicesReply
	d, err := a.ask(ctx, ask{
		kind:     store.DecisionPlan,
		question: q.Text,
		body:     q.Text + contextBlock(q.Context),
		format:   choicesFormat(q.Choices, len(q.BuildsOnFrom) > 0) + filesFormat(q.FilesFor),
		tickets:  q.Tickets,
		holds:    q.Holds,
		check: func(text string) (string, string, error) {
			r, err := checkChoices(q, text)
			if err != nil {
				return "", "", err
			}
			got = r
			return answerText(q.Choices, r), r.Reason, nil
		},
	})
	if err != nil {
		return Answer{}, err
	}
	return Answer{Choices: got.Choices, BuildsOn: got.BuildsOn, Files: got.Files, Reason: got.Reason, Decision: d}, nil
}

// ProposeSurfaces asks the architect for the repo's surface map, from the
// tickets to be planned and the repo itself.
func (a *Architect) ProposeSurfaces(ctx context.Context, tickets []Ticket) ([]Surface, error) {
	return a.ProposeRepoSurfaces(ctx, "", tickets)
}

// ProposeRepoSurfaces asks for the surface map of the repo in dir, one of
// the run's, from its own tickets; an empty dir is the architect's own.
func (a *Architect) ProposeRepoSurfaces(ctx context.Context, dir string, tickets []Ticket) ([]Surface, error) {
	keys := make([]string, len(tickets))
	var list strings.Builder
	for i, t := range tickets {
		keys[i] = t.Key
		fmt.Fprintf(&list, "- %s: %s\n", t.Key, t.Title)
	}
	var got []Surface
	_, err := a.ask(ctx, ask{
		kind:     store.DecisionPlan,
		question: surfacesQuestion,
		body: surfacesQuestion + "\nRead the repo to find them. A surface is code or schema more than one of these tickets may " +
			"change or use; files only one ticket touches are not surfaces. Do not make a shared test or docs folder a surface " +
			"when each ticket only adds its own files there. Mark a surface additive only when each ticket just adds new " +
			"files or entries. Producers of an additive surface may build at the same time, so a surface stays additive " +
			"only while each producer adds new files or entries. Mark a surface docs when it is documentation only (a Postman " +
			"collection, design docs, READMEs): no ticket holds it alone. Give the DB agent (owner \"db\") the migrations surface, if there is one. " +
			"Give a surface a contract file only where the repo's own conventions already keep contracts, such as an " +
			"existing folder of API specs; in a repo that keeps none, leave contract empty: afm keeps the contract itself. " +
			"Name each surface as finely as the code allows: the functions, routes or types tickets change or rely on, listed " +
			"in symbols (such as \"func Total\", \"GET /invoices\", \"type Invoice\"), with paths to the files that hold them, " +
			"never a whole module when tickets touch different parts of it. Mark a surface design only when it is a contract, " +
			"interface, schema, migration order or behaviour another ticket relies on. Only a design holds tickets apart: two " +
			"tickets that only share files build at once, and the later one is brought up to date with the base before it merges.\n\n" +
			"Tickets:\n" + list.String(),
		format: `{"surfaces": [{"name": "area.name", "paths": ["glob/**"], "symbols": [], "contract": "", "owner": "", "design": false, ` +
			`"additive": false, "docs": false}], "reason": "<one or two sentences>"}`,
		tickets: keys,
		dir:     dir,
		check: func(text string) (string, string, error) {
			s, reason, err := checkSurfaces(text)
			if err != nil {
				return "", "", err
			}
			got = s
			names := make([]string, len(s))
			for i, sf := range s {
				names[i] = sf.Name
			}
			return strings.Join(names, ", "), reason, nil
		},
	})
	return got, err
}

const surfacesQuestion = "Which shared surfaces does this repo have for these tickets?"

// ask is one question in the form a turn needs. check reads a reply and
// returns the decision and its reason, or why the reply cannot be used.
// reply, when set, replaces the JSON reply format: the turn decides through
// the hub's tools instead. kind is the store's Decision kind the decision is
// recorded as. large, when set, says what made the body large, for a prompt
// too large to send. dir, when set, is the repo the turn runs in instead
// of the architect's own. holds, when set, is the ticket planning holds
// while a person answers the question. quiet, when set, files no question
// for a person when the reply cannot be used: the caller does without.
type ask struct {
	dir      string
	holds    string
	quiet    bool
	kind     string
	question string
	body     string
	format   string
	reply    string
	tickets  []string
	check    func(text string) (answer, reason string, err error)
	large    func() string
}

// ask runs a fresh turn for the question, and one more if the reply cannot
// be used. Two unusable replies file the question for a person. A runtime
// failure (auth, the usage cap) is returned as it is: it says nothing about
// the question.
func (a *Architect) ask(ctx context.Context, q ask) (store.Decision, error) {
	var problem error
	for range 2 {
		prompt, err := a.prompt(ctx, q, problem)
		if err != nil {
			return store.Decision{}, err
		}
		// The role with no name: no hub, but the turn's use is the architect's.
		dir := cmp.Or(q.dir, a.cfg.Dir)
		res, err := a.rt.Start(ctx, runtime.Request{Dir: dir, Brief: architectBrief, Prompt: prompt, Args: a.args(dir),
			Agent: runtime.Agent{Role: hub.RoleArchitect}})
		if err != nil {
			return store.Decision{}, fmt.Errorf("architect turn: %w", err)
		}
		answer, reason, err := q.check(res.Text)
		if err != nil {
			problem = err
			continue
		}
		tickets := q.tickets
		if tickets == nil {
			tickets = []string{}
		}
		d, err := a.rec.RecordDecision(ctx, store.Decision{RunID: a.cfg.RunID, Kind: q.kind, Question: q.question, Answer: answer, Reason: reason, Tickets: tickets})
		if err != nil {
			return store.Decision{}, fmt.Errorf("record the architect's decision: %w", err)
		}
		return d, nil
	}
	if q.quiet {
		return store.Decision{}, fmt.Errorf("%w: %s (the architect's reply could not be used twice: %w)", ErrNeedsPerson, q.question, problem)
	}
	return store.Decision{}, a.askPerson(ctx, q, problem)
}

// args are a turn's runtime flags in dir: the configured ones, and read
// access to each of the run's other repos.
func (a *Architect) args(dir string) []string {
	if len(a.cfg.AddDirs) == 0 {
		return a.cfg.Args
	}
	out := slices.Clone(a.cfg.Args)
	for _, d := range append([]string{a.cfg.Dir}, a.cfg.AddDirs...) {
		if d != "" && d != dir {
			out = append(out, "--add-dir", d)
		}
	}
	return out
}

// askPerson files the question for a person: one holding a ticket as a
// decision on it (see fileQuestion), any other as the hub's ask_human tool
// would, for the conductor to route to the run's owner.
func (a *Architect) askPerson(ctx context.Context, q ask, problem error) error {
	text := fmt.Sprintf("%s (the architect's reply could not be used twice: %v)", q.question, problem)
	if q.holds != "" {
		if err := a.fileQuestion(ctx, q.holds, text); err != nil {
			return err
		}
		return fmt.Errorf("%w: %s", ErrNeedsPerson, text)
	}
	body, err := json.Marshal(map[string]any{
		"agent": hub.RoleArchitect,
		"args":  map[string]string{"question": text, "owner": a.cfg.Owner},
	})
	if err != nil {
		return fmt.Errorf("file a question: %w", err)
	}
	if _, err := a.rec.AppendEvent(ctx, store.Event{RunID: a.cfg.RunID, Kind: hub.EventAskHuman, Subject: a.cfg.Owner, Body: string(body)}); err != nil {
		return fmt.Errorf("file a question: %w", err)
	}
	return fmt.Errorf("%w: %s", ErrNeedsPerson, text)
}

func contextBlock(c string) string {
	if c == "" {
		return ""
	}
	return "\n\n" + c
}

// choicesFormat is the reply shape for a question's choices, with the
// options each may take, and builds_on when the question offers tickets.
func choicesFormat(choices []Choice, buildsOn bool) string {
	example := map[string]string{}
	var opts strings.Builder
	for _, c := range choices {
		example[c.Name] = c.Options[0]
		fmt.Fprintf(&opts, "\n- %s: %s", c.Name, strings.Join(c.Options, " | "))
	}
	shape := map[string]any{"choices": example, "reason": "<one or two sentences>"}
	if buildsOn {
		shape["builds_on"] = []string{}
	}
	text := compactJSON(shape) + "\nEach choice must be exactly one of its options:" + opts.String()
	if buildsOn {
		text += "\nbuilds_on lists the offered tickets this one builds on, each once; [] when none."
	}
	return text
}

// answerText is a decision's answer as recorded: each choice and its option,
// in the order asked, then the tickets it builds on, if any.
func answerText(choices []Choice, r choicesReply) string {
	parts := make([]string, len(choices), len(choices)+1)
	for i, c := range choices {
		parts[i] = c.Name + "=" + r.Choices[c.Name]
	}
	if len(r.BuildsOn) > 0 {
		parts = append(parts, "builds_on="+strings.Join(r.BuildsOn, " "))
	}
	return strings.Join(parts, ", ")
}
