package pack

import (
	"fmt"
	"regexp"
)

// Intake is [intake]: a team's own skills to run instead of afm's built-in
// review and drafting prompts. Each is optional and stands alone; empty
// keeps the built-in. A skill is named as the operator's Claude Code knows
// it, such as "req-review" or "team:req-review" for a plugin's.
//
// Questions says where review's questions go besides afm's decisions inbox:
// QuestionsTracker also files each as a question ticket in the pack's
// tracker (Jira's Q: tickets), linked to the epic. Empty keeps them in afm.
type Intake struct {
	Review    string
	Draft     string
	Questions string
}

// Where review's questions go.
const (
	QuestionsAfm     = "afm"
	QuestionsTracker = "tracker"
)

// skillName is a skill as a slash command names it: a plugin and a colon,
// optionally, then the skill.
var skillName = regexp.MustCompile(`^([A-Za-z0-9_.-]+:)?[A-Za-z0-9_.-]+$`)

// readIntake reads [intake]; no section keeps both built-in.
func readIntake(t table) (Intake, error) {
	r := reader{t: t, section: "intake"}
	if err := r.only([]string{"review", "draft", "questions"}); err != nil {
		return Intake{}, err
	}
	in := Intake{Review: r.str("review"), Draft: r.str("draft"), Questions: r.str("questions")}
	if r.err != nil {
		return Intake{}, r.err
	}
	switch in.Questions {
	case "", QuestionsTracker:
	case QuestionsAfm:
		in.Questions = ""
	default:
		return Intake{}, fmt.Errorf("[intake] questions %q: use %q or %q", in.Questions, QuestionsAfm, QuestionsTracker)
	}
	for key, name := range map[string]string{"review": in.Review, "draft": in.Draft} {
		if _, set := t[key]; set && !skillName.MatchString(name) {
			return Intake{}, fmt.Errorf("[intake] %s %q is not a skill name, such as req-review or team:req-review", key, name)
		}
	}
	return in, nil
}
