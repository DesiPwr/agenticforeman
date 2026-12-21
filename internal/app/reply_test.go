package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ask stores a message from one of run's agents to the operator.
func ask(t *testing.T, f *backendFixture, from, kind, body string) store.Message {
	t.Helper()
	m, err := f.st.SendMessage(context.Background(), store.Message{RunID: f.run.ID, From: from, To: operator, Kind: kind, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// inboxMessages are the message IDs the inbox lists.
func inboxMessages(t *testing.T, b *backend) []int64 {
	t.Helper()
	items, err := b.Inbox(context.Background(), api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, it := range items {
		if it.Message != 0 {
			ids = append(ids, it.Message)
		}
	}
	return ids
}

// answeredSteps are the timeline steps of DEV-29 that say a question was answered.
func answeredSteps(t *testing.T, b *backend) []api.TimelineStep {
	t.Helper()
	steps, err := b.TicketTimeline(context.Background(), api.Latest, "DEV-29")
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(steps, func(s api.TimelineStep) bool { return !strings.HasSuffix(s.Title, " answered") || s.Kind != "build" })
}

// afm reply answers a builder's question: the text reaches the builder
// and the question leaves the inbox, and so Home.
func TestReplyAnswersABuildersQuestion(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	q := ask(t, f, "builder-DEV-29", store.KindQuestion, "where is the feature map?")
	m, err := f.b.Reply(ctx, api.Latest, q.ID, api.SayOptions{Body: "in docs/map.md"})
	if err != nil {
		t.Fatal(err)
	}
	if m.To != "builder-DEV-29" {
		t.Errorf("reply went to %q, want builder-DEV-29", m.To)
	}
	got, err := f.st.Inbox(ctx, f.run.ID, "builder-DEV-29")
	if err != nil || len(got) != 1 || got[0].Body != "in docs/map.md" || got[0].From != operator {
		t.Fatalf("builder's inbox = %+v, %v", got, err)
	}
	if ids := inboxMessages(t, f.b); slices.Contains(ids, q.ID) {
		t.Errorf("inbox still lists question %d: %v", q.ID, ids)
	}
	steps := answeredSteps(t, f.b)
	if len(steps) != 1 || !strings.Contains(steps[0].Detail, "in docs/map.md") || !strings.Contains(steps[0].Title, "answered") {
		t.Fatalf("answered steps = %+v; want one naming the answer", steps)
	}
	if steps[0].Actor.Kind != api.ActorPerson {
		t.Errorf("answered by %+v, want a person", steps[0].Actor)
	}
}

// afm reply names a message to the operator; another is not found.
func TestReplyRefusesAMessageNotToTheOperator(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	m, err := f.st.SendMessage(ctx, store.Message{RunID: f.run.ID, From: "builder-DEV-29", To: "architect", Kind: store.KindQuestion, Body: "who owns auth?"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{m.ID, 999} {
		if _, err := f.b.Reply(ctx, api.Latest, id, api.SayOptions{Body: "me"}); err == nil {
			t.Errorf("reply to message %d: no error", id)
		}
	}
}

// A message the operator sends to a builder answers its oldest unread
// question in the run, which leaves the inbox; the newer one stays.
func TestAMessageToABuilderAnswersItsOldestQuestion(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	first := ask(t, f, "builder-DEV-29", store.KindQuestion, "where is the feature map?")
	second := ask(t, f, "builder-DEV-29", store.KindQuestion, "which db?")
	if _, err := f.b.Say(ctx, api.Latest, "builder-DEV-29", api.SayOptions{Body: "in docs/map.md"}); err != nil {
		t.Fatal(err)
	}
	ids := inboxMessages(t, f.b)
	if slices.Contains(ids, first.ID) || !slices.Contains(ids, second.ID) {
		t.Fatalf("inbox lists %v; want %d answered and %d still open", ids, first.ID, second.ID)
	}
	steps := answeredSteps(t, f.b)
	if len(steps) != 1 || !strings.Contains(steps[0].Detail, "where is the feature map?") || !strings.Contains(steps[0].Detail, "in docs/map.md") {
		t.Fatalf("answered steps = %+v; want one naming the question and its answer", steps)
	}
}

// A builder with no open question is unaffected by a message: other
// agents' questions and its own plain messages stay in the inbox.
func TestAMessageToABuilderWithNoQuestionAnswersNothing(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	other := ask(t, f, "builder-DEV-28", store.KindQuestion, "which db?")
	note := ask(t, f, "builder-DEV-29", store.KindInfo, "fyi: tests are slow")
	if _, err := f.b.Say(ctx, api.Latest, "builder-DEV-29", api.SayOptions{Body: "use sqlite"}); err != nil {
		t.Fatal(err)
	}
	if ids := inboxMessages(t, f.b); !slices.Contains(ids, other.ID) || !slices.Contains(ids, note.ID) {
		t.Fatalf("inbox lists %v; want %d and %d still there", ids, other.ID, note.ID)
	}
	if steps := answeredSteps(t, f.b); len(steps) != 0 {
		t.Fatalf("answered steps = %+v; want none", steps)
	}
}

// The Reply option says how to answer from the command line.
func TestTheReplyOptionSaysTheCommandLine(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	q := ask(t, f, "builder-DEV-29", store.KindQuestion, "which db?")
	it := feedItemOf(t, f.b, fmt.Sprintf("question:%d", q.ID))
	if len(it.Options) != 1 || !strings.Contains(it.Options[0].Why, fmt.Sprintf("afm reply --run %d %d", f.run.ID, q.ID)) {
		t.Fatalf("options = %+v; want the reply option to name afm reply", it.Options)
	}
}
