package tracker

import (
	"strings"
	"testing"
)

func TestAnswerOption(t *testing.T) {
	options := []string{"Add actor fields as contract v3", "Keep v2 and drop the request", "Split DEV-138"}
	tests := []struct {
		name     string
		body     string
		option   int
		note     string
		answered bool
	}{
		{name: "number", body: "Answer: 2", option: 2, answered: true},
		{name: "number with a note", body: "Answer: 1. Ship it as v3; tell DEV-137's owner.", option: 1, note: "Ship it as v3; tell DEV-137's owner.", answered: true},
		{name: "option word", body: "Answer: option 3", option: 3, answered: true},
		{name: "lower case and spaces", body: "  answer:   2 ", option: 2, answered: true},
		{name: "note on the next line", body: "Answer: 2\nNot worth a new version.", option: 2, note: "Not worth a new version.", answered: true},
		{name: "option text", body: "Answer: Keep v2 and drop the request", option: 2, answered: true},
		{name: "option text then a note", body: "Answer: keep v2 and drop the request, for now", option: 2, note: "for now", answered: true},
		{name: "not an answer", body: "I think 2 is right", answered: false},
		{name: "answer naming no option", body: "Answer: maybe later", answered: false},
		{name: "number out of range", body: "Answer: 4", answered: false},
		{name: "zero", body: "Answer: 0", answered: false},
		{name: "number inside a word", body: "Answer: 2nd thoughts", answered: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			option, note, ok := AnswerOption(tt.body, options)
			if ok != tt.answered || option != tt.option || note != tt.note {
				t.Errorf("AnswerOption(%q) = %d, %q, %v; want %d, %q, %v", tt.body, option, note, ok, tt.option, tt.note, tt.answered)
			}
		})
	}
}

func TestAnswerText(t *testing.T) {
	tests := []struct {
		body, text string
		answer     bool
	}{
		{"Answer: it depends on the market ", "it depends on the market", true},
		{"answer:2", "2", true},
		{"I think 2", "", false},
	}
	for _, tt := range tests {
		if text, ok := AnswerText(tt.body); text != tt.text || ok != tt.answer {
			t.Errorf("AnswerText(%q) = %q, %v; want %q, %v", tt.body, text, ok, tt.text, tt.answer)
		}
	}
}

func TestQuestionTicketSaysHowToAnswer(t *testing.T) {
	q := validQuestion()
	q.HowToAnswer = "Answer with a comment starting Answer: and the option's number."
	got, err := q.Ticket()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got.Description, "Raised from: https://example.com/review\n\n"+q.HowToAnswer) {
		t.Errorf("description = %q, want it to end with how to answer", got.Description)
	}
}
