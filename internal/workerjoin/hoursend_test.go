package workerjoin

import (
	"testing"
	"time"
)

// placement reads an approved machine's hours by the grammar
// approval checks them by: whether now is inside them, and when the span
// it is in ends, crossing midnight where a span does.
func TestHoursEnd(t *testing.T) {
	t.Parallel()
	mon := func(h, m int) time.Time { return time.Date(2026, 12, 14, h, m, 0, 0, time.UTC) } // a Monday
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, 14+day, h, m, 0, 0, time.UTC) }
	for _, tt := range []struct {
		name, hours string
		now         time.Time
		end         time.Time
		inside      bool
	}{
		{"no hours is always, with no end", "", mon(3, 0), time.Time{}, true},
		{"inside a weekday window", "Mon-Fri 09:00-18:00", mon(17, 50), mon(18, 0), true},
		{"a window with no days", "09:00-18:00", mon(17, 50), mon(18, 0), true},
		{"after the window", "Mon-Fri 09:00-17:00", mon(17, 50), time.Time{}, false},
		{"not one of its days", "Sat-Sun 09:00-18:00", mon(12, 0), time.Time{}, false},
		{"a day list", "Mon,Wed 08:00-12:00", mon(11, 0), mon(12, 0), true},
		{"a day list, a day not in it", "Mon,Wed 08:00-12:00", at(1, 11, 0), time.Time{}, false},
		{"the second of several windows", "Mon-Fri 09:00-18:00; Sat 10:00-14:00", at(5, 13, 0), at(5, 14, 0), true},
		{"an overnight span before midnight", "22:00-06:00", mon(23, 0), at(1, 6, 0), true},
		{"an overnight span after midnight", "22:00-06:00", mon(2, 30), mon(6, 0), true},
		{"outside an overnight span", "22:00-06:00", mon(12, 0), time.Time{}, false},
		{"every minute of the week has no end", "00:00-24:00", mon(12, 0), time.Time{}, true},
		{"windows that meet run on to the last", "Mon 09:00-12:00; Mon 12:00-15:00", mon(11, 0), mon(15, 0), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			end, inside, err := HoursEnd(tt.hours, tt.now)
			if err != nil {
				t.Fatal(err)
			}
			if inside != tt.inside || !end.Equal(tt.end) {
				t.Errorf("HoursEnd(%q, %s) = %v, %v; want %v, %v", tt.hours, tt.now, end, inside, tt.end, tt.inside)
			}
		})
	}
	for _, bad := range []string{"whenever", "Mon-Fri 9-5", "Xyz 09:00-18:00"} {
		if _, _, err := HoursEnd(bad, mon(12, 0)); err == nil {
			t.Errorf("HoursEnd(%q) read it", bad)
		}
	}
}
