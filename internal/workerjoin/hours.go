package workerjoin

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// A machine's hours are when it builds: empty is any time, otherwise one
// or more windows split by ";", each days and a time span, such as
// "Mon-Fri 09:00-18:00" or "Mon,Wed 08:00-12:00; Sat 10:00-14:00". Days
// left out are every day; a span ending at or before its start runs past
// midnight into the next day. They are read as minutes of the week, so
// chosen hours can be checked to lie within offered ones.

const (
	minutesPerDay  = 24 * 60
	minutesPerWeek = 7 * minutesPerDay
)

var dayNames = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// week marks each minute of the week the hours cover.
type week [minutesPerWeek]bool

// CheckHours says whether hours read, and if not, why.
func CheckHours(hours string) error {
	_, err := parseHours(hours)
	return err
}

// HoursWithin refuses chosen hours, wrapping ErrWidens, that cover any
// minute the offered hours do not; an unreadable value is an error of its
// own.
func HoursWithin(offered, chosen string) error {
	off, err := parseHours(offered)
	if err != nil {
		return fmt.Errorf("the hours it offered: %w", err)
	}
	ch, err := parseHours(chosen)
	if err != nil {
		return err
	}
	for m := range minutesPerWeek {
		if ch[m] && !off[m] {
			if strings.TrimSpace(chosen) == "" {
				return fmt.Errorf("any time, where it offered %q: %w", offered, ErrWidens)
			}
			return fmt.Errorf("hours %q, outside the %q it offered: %w", chosen, offered, ErrWidens)
		}
	}
	return nil
}

func parseHours(hours string) (*week, error) {
	w := &week{}
	if strings.TrimSpace(hours) == "" {
		for m := range w {
			w[m] = true
		}
		return w, nil
	}
	for _, window := range strings.Split(hours, ";") {
		if err := w.add(window); err != nil {
			return nil, fmt.Errorf("hours %q: %w", hours, err)
		}
	}
	return w, nil
}

// add marks one window, such as "Mon-Fri 09:00-18:00".
func (w *week) add(window string) error {
	fields := strings.Fields(window)
	var days []int
	var span string
	switch len(fields) {
	case 1:
		days, span = []int{0, 1, 2, 3, 4, 5, 6}, fields[0]
	case 2:
		var err error
		if days, err = parseDays(fields[0]); err != nil {
			return err
		}
		span = fields[1]
	default:
		return fmt.Errorf("%q is not days and a time span, such as Mon-Fri 09:00-18:00", strings.TrimSpace(window))
	}
	from, to, err := parseSpan(span)
	if err != nil {
		return err
	}
	length := to - from
	if length <= 0 {
		length += minutesPerDay
	}
	for _, d := range days {
		for m := range length {
			w[(d*minutesPerDay+from+m)%minutesPerWeek] = true
		}
	}
	return nil
}

// parseDays reads "Mon-Fri", "Sat" or "Mon,Wed,Fri" as days from Monday,
// 0. A range may wrap past Sunday, as "Fri-Mon".
func parseDays(s string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(s, ",") {
		first, last, isRange := strings.Cut(part, "-")
		a, err := day(first)
		if err != nil {
			return nil, err
		}
		b := a
		if isRange {
			if b, err = day(last); err != nil {
				return nil, err
			}
		}
		for d := a; ; d = (d + 1) % 7 {
			out = append(out, d)
			if d == b {
				break
			}
		}
	}
	return out, nil
}

func day(s string) (int, error) {
	for i, n := range dayNames {
		if strings.EqualFold(s, n) {
			return i, nil
		}
	}
	return 0, fmt.Errorf("%q is not a day; use Mon, Tue, Wed, Thu, Fri, Sat or Sun", s)
}

// parseSpan reads "09:00-18:00" as minutes of the day; the end may be
// 24:00.
func parseSpan(s string) (from, to int, err error) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, fmt.Errorf("%q is not a time span, such as 09:00-18:00", s)
	}
	if from, err = clock(a, false); err != nil {
		return 0, 0, err
	}
	if to, err = clock(b, true); err != nil {
		return 0, 0, err
	}
	if from == to {
		return 0, 0, fmt.Errorf("%q starts and ends at the same time", s)
	}
	return from, to, nil
}

var errClock = errors.New("not a time of day, such as 09:00")

// clock reads "09:00" as minutes since midnight; with end, 24:00 too.
func clock(s string, end bool) (int, error) {
	h, m, ok := strings.Cut(s, ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	switch {
	case !ok || err1 != nil || err2 != nil || len(m) != 2 || mm < 0 || mm > 59 || hh < 0:
		return 0, fmt.Errorf("%q is %w", s, errClock)
	case hh == 24 && mm == 0 && end:
		return minutesPerDay, nil
	case hh > 23:
		return 0, fmt.Errorf("%q is %w", s, errClock)
	}
	return hh*60 + mm, nil
}
