package cli

import (
	"context"
	"strings"
	"testing"
)

func TestIntakeDismiss(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		empty    bool
		wantCall string
		wantOut  string
	}{
		{"one", []string{"intake", "dismiss", "4", "--epic", "SHOP-1", "--reason", "duplicate of SHOP-9"},
			false, "dismiss epic change SHOP-1 4 reason=duplicate of SHOP-9", "Dismissed change 4 of SHOP-1; nothing was written to the tracker."},
		{"all", []string{"intake", "dismiss", "--all", "--epic", "SHOP-1", "--reason", "withdrawn"},
			false, "dismiss epic changes SHOP-1 reason=withdrawn", "Dismissed 2 changes of SHOP-1 (4, 5); nothing was written to the tracker."},
		{"none", []string{"intake", "dismiss", "--all", "--epic", "SHOP-1", "--reason", "withdrawn"},
			true, "dismiss epic changes SHOP-1 reason=withdrawn", "SHOP-1 has no changes waiting."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &apiBackend{empty: tt.empty}
			a, stdout, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if got := b.lastCall(); got != tt.wantCall {
				t.Errorf("call = %q, want %q", got, tt.wantCall)
			}
			if !strings.Contains(stdout.String(), tt.wantOut) {
				t.Errorf("output = %q, want %q", stdout, tt.wantOut)
			}
		})
	}
}

func TestIntakeDismissUsage(t *testing.T) {
	for _, args := range [][]string{
		{"intake", "dismiss", "4", "--epic", "SHOP-1"},
		{"intake", "dismiss", "4", "--reason", "x"},
		{"intake", "dismiss", "--epic", "SHOP-1", "--reason", "x"},
		{"intake", "dismiss", "4", "--all", "--epic", "SHOP-1", "--reason", "x"},
		{"intake", "dismiss", "x", "--epic", "SHOP-1", "--reason", "x"},
		{"intake", "dismiss", "4", "5", "--epic", "SHOP-1", "--reason", "x"},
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
