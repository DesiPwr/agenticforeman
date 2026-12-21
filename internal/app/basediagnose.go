package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The architect's verdicts on a red base: a fix afm can draft, or a
// failure that contradicts a requirement and needs a product call.
const (
	verdictFix     = "fix"
	verdictProduct = "product"
)

// diagnosis is the architect's afm-repair block.
type diagnosis struct {
	Verdict     string   `json:"verdict"`
	Summary     string   `json:"summary"`
	Context     string   `json:"context"`
	Criteria    []string `json:"criteria"`
	Requirement string   `json:"requirement"`
	Why         string   `json:"why"`
}

const repairFence = "```afm-repair"

// errNoDiagnosis is a reply with no afm-repair block afm can use.
var errNoDiagnosis = errors.New("the architect's reply has no usable afm-repair block")

// parseDiagnosis reads the last afm-repair block of the architect's reply.
func parseDiagnosis(text string) (diagnosis, error) {
	start := strings.LastIndex(text, repairFence)
	if start < 0 {
		return diagnosis{}, errNoDiagnosis
	}
	body, _, ok := strings.Cut(text[start+len(repairFence):], "```")
	if !ok {
		return diagnosis{}, fmt.Errorf("%w: block not closed", errNoDiagnosis)
	}
	var d diagnosis
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		return diagnosis{}, fmt.Errorf("%w: %w", errNoDiagnosis, err)
	}
	d.Criteria = slices.DeleteFunc(d.Criteria, func(c string) bool { return strings.TrimSpace(c) == "" })
	switch {
	case d.Verdict == verdictProduct && strings.TrimSpace(d.Requirement) != "":
		return d, nil
	case d.Verdict == verdictFix && strings.TrimSpace(d.Summary) != "" && len(d.Criteria) > 0:
		return d, nil
	}
	return diagnosis{}, fmt.Errorf("%w: a fix needs a summary and criteria, a product call the requirement", errNoDiagnosis)
}

// diagnose asks the architect why rep's base went red, against the merged
// ticket's criteria and the requirements its epic lists, and to draft the
// fix. problem says why there is no diagnosis, empty when there is one.
func (b *backend) diagnose(ctx context.Context, rep baseRepair, logs []github.FailedCheck) (diagnosis, string) {
	r, err := b.st.GetRun(ctx, rep.RunID)
	if err != nil {
		return diagnosis{}, fmt.Sprintf("afm could not read run %d: %v", rep.RunID, err)
	}
	o, _, err := b.fixOptions(ctx, r, rep.Ticket)
	if err != nil {
		b.cfg.Log.Warn("read the merged run's options for the diagnosis", "run", r.ID, "err", err)
	}
	prompt := repairPrompt(rep, r.Epic, logs, b.mergedTicket(ctx, rep.Ticket), b.epicRequirements(ctx, r.Epic))
	res, err := b.askArchitect(ctx, r.ID, runtime.Request{Dir: o.Repo, Prompt: prompt, Args: architectArgs()})
	if err != nil {
		return diagnosis{}, err.Error()
	}
	d, err := parseDiagnosis(res.Text)
	if err != nil {
		return diagnosis{}, err.Error()
	}
	return d, ""
}

// diagnoseTries is how often afm starts the diagnosis turn: once more after
// a failure, which is often the CLI or the service passing.
const diagnoseTries = 2

// askArchitect takes the diagnosis turn, logging each failure with its
// cause and trying once more. A turn that ran out its time cap is not
// tried again: a second would cost as long.
func (b *backend) askArchitect(ctx context.Context, runID int64, req runtime.Request) (runtime.Result, error) {
	var err error
	for try := 1; try <= diagnoseTries; try++ {
		var res runtime.Result
		if res, err = b.architectTurn(ctx, runID, req); err == nil {
			return res, nil
		}
		b.cfg.Log.Warn("the diagnosis architect failed", "run", runID, "try", try, "err", err)
		if errors.Is(err, runtime.ErrTimeCap) || ctx.Err() != nil {
			break
		}
	}
	return runtime.Result{}, err
}

func (b *backend) architectTurn(ctx context.Context, runID int64, req runtime.Request) (runtime.Result, error) {
	rt, err := b.architect()
	if err != nil {
		return runtime.Result{}, fmt.Errorf("the architect could not start: %w", err)
	}
	res, err := runtime.NewMetered(rt, b.st, runID, nil).Start(ctx, req)
	if err != nil {
		return runtime.Result{}, fmt.Errorf("the architect's turn failed: %w", err)
	}
	return res, nil
}

// mergedTicket is the merged ticket as the tracker has it, for its
// criteria, or a line saying it could not be read.
func (b *backend) mergedTicket(ctx context.Context, key string) string {
	if b.cfg.Tracker == nil {
		return "(afm has no tracker to read it from)"
	}
	tr, err := b.cfg.Tracker()
	if err != nil {
		return fmt.Sprintf("(the tracker could not be opened: %v)", err)
	}
	t, err := tr.Get(ctx, key)
	if err != nil {
		return fmt.Sprintf("(it could not be read: %v)", err)
	}
	return t.Title + "\n\n" + t.Description
}

// requirementBytes is the most of each requirements document the
// diagnosis quotes; the architect reads the rest in the repo if it needs to.
const requirementBytes = 12000

// epicRequirements are the newest version of each requirements document
// taken in for epic, as "name version" and its text.
func (b *backend) epicRequirements(ctx context.Context, epic string) []store.IntakeDoc {
	docs, err := b.st.ListIntakes(ctx)
	if err != nil {
		b.cfg.Log.Warn("read the epic's requirements", "epic", epic, "err", err)
		return nil
	}
	var out []store.IntakeDoc
	for _, d := range docs {
		if d.Epic != epic {
			continue
		}
		if i := slices.IndexFunc(out, func(o store.IntakeDoc) bool { return o.Name == d.Name }); i >= 0 {
			if d.ID > out[i].ID {
				out[i] = d
			}
			continue
		}
		out = append(out, d)
	}
	return out
}

func repairPrompt(rep baseRepair, epic string, logs []github.FailedCheck, merged string, reqs []store.IntakeDoc) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are the architect. The %s branch of %s went red after afm merged %s: CI failed on %s (%s).\n",
		rep.Base, rep.Repo, rep.Merge, rep.Tip, strings.Join(rep.Failing, ", "))
	b.WriteString("Diagnose why, against the merged ticket's acceptance criteria and the requirements the epic lists, " +
		"and draft the ticket that turns it green again. Read the code in the repo as you need.\n\n")
	b.WriteString("## Failing jobs and the failure lines of their logs\n")
	for _, f := range logs {
		fmt.Fprintf(&b, "\n### %s\n%s\n", f.Name, f.Log)
		for _, r := range f.Related {
			fmt.Fprintf(&b, "\n### %s (same workflow run)\n%s\n", r.Name, r.Log)
		}
	}
	if len(logs) == 0 {
		b.WriteString("\n(afm could not read the logs)\n")
	}
	fmt.Fprintf(&b, "\n## The merged ticket %s\n\n%s\n", rep.Ticket, merged)
	fmt.Fprintf(&b, "\n## The requirements the epic %q lists\n", epic)
	for _, d := range reqs {
		text := d.Text
		if len(text) > requirementBytes {
			text = text[:requirementBytes] + "\n(cut short)"
		}
		fmt.Fprintf(&b, "\n### %s %s\n%s\n", d.Name, d.Version, text)
	}
	if len(reqs) == 0 {
		b.WriteString("\n(afm holds no requirements document for this epic)\n")
	}
	b.WriteString(`
## Your answer
If the failure contradicts a requirement, or fixing it needs a product call, propose no fix: name the requirement.
Otherwise draft the fix ticket: a summary, its context (the failing tests and what the merge changed), and acceptance
criteria a builder can test. End your reply with exactly one block, either

` + repairFence + `
{"verdict":"fix","summary":"...","context":"...","criteria":["..."],"why":"..."}
` + "```" + `

or

` + repairFence + `
{"verdict":"product","requirement":"<document and clause>","why":"..."}
` + "```\n")
	return b.String()
}
