package api

import (
	"errors"
	"slices"
	"testing"
)

func TestCleanTickets(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
		bad  bool
	}{
		{name: "none", in: nil, want: nil},
		{name: "trimmed, each once, in order", in: []string{" XY-2", "XY-1 ", "XY-2"}, want: []string{"XY-2", "XY-1"}},
		{name: "blank", in: []string{"XY-1", " "}, bad: true},
		{name: "two in one", in: []string{"XY-1,XY-2"}, bad: true},
		{name: "a space inside", in: []string{"XY 1"}, bad: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CleanTickets(tt.in)
			if tt.bad {
				if !errors.Is(err, ErrInvalid) {
					t.Errorf("err = %v, want ErrInvalid", err)
				}
				return
			}
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("CleanTickets(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
			}
		})
	}
}
