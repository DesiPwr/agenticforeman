package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestEpicStart(t *testing.T) {
	doc := filepath.Join(t.TempDir(), "shop.md")
	tests := []struct {
		name     string
		args     []string
		wantCall string
		wantOut  []string
	}{
		{name: "review and draft", args: []string{"epic", "start", "SHOP-1", doc},
			wantCall: "start epic SHOP-1 path=" + doc + " existing=false",
			wantOut:  []string{"Started SHOP-1 from shop v1.0: reviewing.", "afm serve follows"}},
		{name: "tickets already exist", args: []string{"epic", "start", "--existing", "SHOP-1", doc},
			wantCall: "start epic SHOP-1 path=" + doc + " existing=true",
			wantOut: []string{"Started SHOP-1 from shop v1.0 as the baseline of its 2 existing tickets: ready to build.",
				"1 clause no ticket carries: shop@v1.0#2.s1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &apiBackend{}
			a, stdout, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if got := b.lastCall(); got != tt.wantCall {
				t.Errorf("call = %q, want %q", got, tt.wantCall)
			}
			for _, want := range tt.wantOut {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, stdout)
				}
			}
		})
	}
}

func TestEpicUsage(t *testing.T) {
	for _, args := range [][]string{
		{"epic"},
		{"epic", "stop", "SHOP-1"},
		{"epic", "start", "SHOP-1"},
		{"epic", "start", "SHOP-1", "a.md", "b.md"},
	} {
		b := &apiBackend{}
		a, _, stderr := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitUsage {
			t.Errorf("%v: exit %d, want usage: %s", args, code, stderr)
		}
		if b.lastCall() != "" {
			t.Errorf("%v: called %q", args, b.lastCall())
		}
	}
}
