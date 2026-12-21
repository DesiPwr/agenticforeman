package api

import (
	"maps"
	"strings"
	"testing"
)

// A project names a one-test command per test runner, as
// test_commands, changed like its checks and listed in its history; an
// empty map clears them.
func TestAProjectKeepsNamedOneTestCommands(t *testing.T) {
	p := fakeProject()
	got, by, err := applyProjectUpdate(p, []byte(`{"by":"ann","test_commands":{"e2e":" npx playwright test -g {test} {package} ","go":"go test -run {test} {package}"}}`))
	if err != nil || by != "ann" {
		t.Fatalf("applyProjectUpdate = %v, %q", err, by)
	}
	want := map[string]string{"e2e": "npx playwright test -g {test} {package}", "go": "go test -run {test} {package}"}
	if !maps.Equal(got.Options.TestCommands, want) {
		t.Fatalf("test commands = %q, want %q", got.Options.TestCommands, want)
	}
	ch := p.Changes(got)
	if len(ch) != 1 || ch[0].Field != "test_commands" || !strings.Contains(ch[0].To, "e2e=npx playwright test -g {test} {package}") {
		t.Errorf("Changes = %+v, want test_commands listing e2e", ch)
	}
	cleared, _, err := applyProjectUpdate(got, []byte(`{"by":"ann","test_commands":{}}`))
	if err != nil || len(cleared.Options.TestCommands) != 0 {
		t.Fatalf("clear: %v, test commands %q, want none", err, cleared.Options.TestCommands)
	}
	for body, reason := range map[string]string{
		`{"by":"ann","test_commands":["go test"]}`:                              "map",
		`{"by":"ann","test_commands":{"":"go test -run {test} {package}"}}`:     "name",
		`{"by":"ann","test_commands":{"e 2e":"go test -run {test} {package}"}}`: "name",
		`{"by":"ann","test_commands":{"go":"go test ./..."}}`:                   "{test}",
	} {
		_, _, err := applyProjectUpdate(p, []byte(body))
		fe, ok := AsFieldError(err)
		if !ok || fe.Field != "test_commands" || !strings.Contains(fe.Reason, reason) {
			t.Errorf("%s: err = %v, want test_commands refused with %q", body, err, reason)
		}
	}
}

// Check_repeat_max caps run_check's repeat; zero is afm's
// default, a negative cap is refused.
func TestCheckRepeatMaxIsASetting(t *testing.T) {
	s, _, err := applyUpdate(DefaultSettings(), []byte(`{"by":"ann","check_repeat_max":50}`))
	if err != nil || s.CheckRepeatMax != 50 {
		t.Fatalf("applyUpdate = %+v, %v; want check_repeat_max 50", s, err)
	}
	if o := (RunOptions{}).WithSettings(s); o.CheckRepeatMax != 50 || o.Settings().CheckRepeatMax != 50 {
		t.Errorf("options = %d, want the setting carried both ways", o.CheckRepeatMax)
	}
	_, _, err = applyUpdate(DefaultSettings(), []byte(`{"by":"ann","check_repeat_max":-1}`))
	if fe, ok := AsFieldError(err); !ok || fe.Field != "check_repeat_max" {
		t.Errorf("err = %v, want check_repeat_max refused", err)
	}
}
