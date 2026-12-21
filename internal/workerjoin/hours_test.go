package workerjoin

import (
	"errors"
	"testing"
)

func TestHoursReadAsTheyAreWritten(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{
		"", "  ", "Mon-Fri 09:00-18:00", "mon-fri 9:00-18:00", "Sat 10:00-14:00", "Mon,Wed,Fri 08:00-12:00",
		"Mon-Fri 09:00-12:00; Mon-Fri 13:00-18:00", "09:00-17:00", "Fri-Mon 20:00-24:00", "Mon-Fri 22:00-06:00",
	} {
		if err := CheckHours(ok); err != nil {
			t.Errorf("CheckHours(%q) = %v, want it read", ok, err)
		}
	}
	for _, bad := range []string{
		"whenever", "Mon-Fri", "Mon-Fri 09:00", "Funday 09:00-10:00", "Mon-Fri 25:00-26:00", "Mon-Fri 09:60-10:00",
		"Mon-Fri 09:00-09:00", "Mon-Fri 09:00-18:00;", "Mon-Fri 09:00-18:00 extra", "Mon- 09:00-10:00",
	} {
		if err := CheckHours(bad); err == nil {
			t.Errorf("CheckHours(%q) read, want it refused", bad)
		}
	}
}

// Adjusting a machine's hours may only keep them inside what it offered.
func TestHoursWithinNeverWiden(t *testing.T) {
	t.Parallel()
	cases := []struct {
		offered, chosen string
		widens          bool
	}{
		{"", "", false},
		{"", "Mon-Fri 09:00-18:00", false},
		{"Mon-Fri 09:00-18:00", "Mon-Fri 09:00-18:00", false},
		{"Mon-Fri 09:00-18:00", "mon-fri 9:00-18:00", false},
		{"Mon-Fri 09:00-18:00", "Tue,Thu 10:00-12:00", false},
		{"Mon-Fri 09:00-18:00", "Mon-Fri 09:00-12:00; Wed 13:00-18:00", false},
		{"Mon-Fri 22:00-06:00", "Tue 23:00-02:00", false},
		{"Mon-Fri 09:00-18:00", "", true},
		{"Mon-Fri 09:00-18:00", "Mon-Sat 09:00-18:00", true},
		{"Mon-Fri 09:00-18:00", "Mon-Fri 08:00-18:00", true},
		{"Mon-Fri 09:00-18:00", "Mon-Fri 09:00-18:01", true},
		{"Mon-Fri 09:00-18:00", "09:00-10:00", true},
		{"Fri 22:00-06:00", "Sat 05:00-07:00", true},
	}
	for _, c := range cases {
		err := HoursWithin(c.offered, c.chosen)
		if c.widens != errors.Is(err, ErrWidens) {
			t.Errorf("HoursWithin(%q, %q) = %v, want widening %v", c.offered, c.chosen, err, c.widens)
		}
	}
	if err := HoursWithin("Mon-Fri 09:00-18:00", "soon"); err == nil || errors.Is(err, ErrWidens) {
		t.Errorf("unreadable chosen hours = %v, want an error that is not a widening", err)
	}
}
