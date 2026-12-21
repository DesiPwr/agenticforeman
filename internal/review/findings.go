package review

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrNoReview means the reviewer did not end with a valid findings block, so
// the branch cannot be judged.
var ErrNoReview = errors.New("reviewer gave no valid afm-review block")

// ErrNoQA means QA did not end with a valid findings block, so the branch
// cannot be judged against its criteria.
var ErrNoQA = errors.New("QA gave no valid afm-qa block")

// Severity says whether a finding blocks the pull request.
type Severity string

// Must-fix findings go back to the builder; should-fix ones are kept for the
// pull request but do not block it.
const (
	MustFix   Severity = "must-fix"
	ShouldFix Severity = "should-fix"
)

// Finding is one problem the reviewer or QA found.
type Finding struct {
	Severity Severity `json:"severity"`
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Summary  string   `json:"summary"`
	// Rule names the rule afm's own code raised the finding under, so a
	// person's waiver of it matches it exactly; empty for an
	// agent's finding.
	Rule string `json:"rule,omitempty"`
}

// Where is the finding's location as file:line, or just the file.
func (f Finding) Where() string {
	if f.Line > 0 {
		return fmt.Sprintf("%s:%d", f.File, f.Line)
	}
	return f.File
}

const (
	reviewFence = "```afm-review"
	qaFence     = "```afm-qa"
)

// ParseFindings reads the last afm-review block in the reviewer's reply.
func ParseFindings(text string) ([]Finding, error) {
	return parseBlock(text, reviewFence, ErrNoReview)
}

// ParseQAFindings reads the last afm-qa block in QA's reply. It has the
// reviewer's shape, so a pack's QA can report the same way.
func ParseQAFindings(text string) ([]Finding, error) {
	qa, err := ParseQA(text)
	return qa.Findings, err
}

// CIStep is a criterion only CI can show holds, such as a CI run's timing,
// which QA leaves for afm to check once the pull request's CI finishes:
// Check, when set, is the CI check that must pass, as GitHub shows it or by
// job alone, and MaxSeconds, when set, the longest it may run.
type CIStep struct {
	Criterion  string `json:"criterion"`
	Check      string `json:"check,omitempty"`
	MaxSeconds int    `json:"max_seconds,omitempty"`
}

// QA is a QA reply's afm-qa block: its findings, and the criteria it left
// for the CI step.
type QA struct {
	Findings []Finding
	CIStep   []CIStep
}

// ParseQA reads the last afm-qa block in QA's reply.
func ParseQA(text string) (QA, error) {
	body, err := blockBody(text, qaFence, ErrNoQA)
	if err != nil {
		return QA{}, err
	}
	findings, err := parseFindings(body, ErrNoQA)
	if err != nil {
		return QA{}, err
	}
	var v struct {
		CIStep []CIStep `json:"ci_step"`
	}
	// A ci_step of the wrong shape is refused, not read as none: the
	// criteria it holds would otherwise never be checked.
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		return QA{}, fmt.Errorf("%w: ci_step: %w", ErrNoQA, err)
	}
	for _, c := range v.CIStep {
		switch {
		case strings.TrimSpace(c.Criterion) == "":
			return QA{}, fmt.Errorf("%w: a ci_step entry names no criterion", ErrNoQA)
		case c.MaxSeconds < 0:
			return QA{}, fmt.Errorf("%w: ci_step %q has a negative max_seconds", ErrNoQA, c.Criterion)
		case c.MaxSeconds > 0 && c.Check == "":
			return QA{}, fmt.Errorf("%w: ci_step %q has a max_seconds but no check to time", ErrNoQA, c.Criterion)
		}
	}
	return QA{Findings: findings, CIStep: v.CIStep}, nil
}

func parseBlock(text, fence string, errNone error) ([]Finding, error) {
	body, err := blockBody(text, fence, errNone)
	if err != nil {
		return nil, err
	}
	return parseFindings(body, errNone)
}

// blockBody is what the last block opened by fence holds.
func blockBody(text, fence string, errNone error) (string, error) {
	start := strings.LastIndex(text, fence)
	if start < 0 {
		return "", errNone
	}
	body := text[start+len(fence):]
	end := strings.Index(body, "```")
	if end < 0 {
		return "", fmt.Errorf("%w: block not closed", errNone)
	}
	return body[:end], nil
}

func parseFindings(body string, errNone error) ([]Finding, error) {
	var v struct {
		Findings *[]Finding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		return nil, fmt.Errorf("%w: %w", errNone, err)
	}
	if v.Findings == nil {
		return nil, fmt.Errorf("%w: no findings list", errNone)
	}
	for _, f := range *v.Findings {
		if f.Severity != MustFix && f.Severity != ShouldFix {
			return nil, fmt.Errorf("%w: severity %q is not must-fix or should-fix", errNone, f.Severity)
		}
	}
	return *v.Findings, nil
}
