package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// intakePack is a file pack whose [intake] names section's skills.
func intakePack(t *testing.T, section string) string {
	t.Helper()
	dir := filePack(t, "")
	f, err := os.OpenFile(filepath.Join(dir, pack.FileName), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString("\n[intake]\n" + section); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPackCheckNamesSkillsNotInstalled(t *testing.T) {
	t.Parallel()
	config := t.TempDir()
	if err := os.MkdirAll(filepath.Join(config, "skills", "req-review"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "skills", "req-review", "SKILL.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string { return map[string]string{"CLAUDE_CONFIG_DIR": config}[k] }
	tests := []struct {
		name, section string
		missing       []string
	}{
		{"installed", "review = \"req-review\"\n", nil},
		{"draft missing", "review = \"req-review\"\ndraft = \"team:ticket-drafting\"\n", []string{"draft", "team:ticket-drafting"}},
		{"both missing", "review = \"nope\"\ndraft = \"also-nope\"\n", []string{"review", "nope", "draft", "also-nope"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			checkMissing(t, packCheck(context.Background(), intakePack(t, tt.section), env, &composeConfig{}, &out), tt.missing)
		})
	}
}

// checkMissing checks err names every word of missing, and that a skill is
// not installed, or is nil when nothing is missing.
func checkMissing(t *testing.T, err error, missing []string) {
	t.Helper()
	switch {
	case missing == nil && err != nil:
		t.Fatalf("packCheck: %v", err)
	case missing == nil:
		return
	case err == nil:
		t.Fatal("packCheck passed with a skill not installed")
	}
	for _, word := range append(missing, "not installed") {
		if !strings.Contains(err.Error(), word) {
			t.Errorf("err = %v, want it to name %q", err, word)
		}
	}
}

// No [intake] asks nothing of the operator's Claude Code.
func TestPackCheckWithoutIntakeNeedsNoSkills(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := packCheck(context.Background(), filePack(t, ""), noEnv, &composeConfig{}, &out); err != nil {
		t.Errorf("packCheck: %v", err)
	}
}
