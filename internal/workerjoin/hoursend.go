package workerjoin

import "time"

// HoursEnd reads hours as approval checks them and says whether now, in
// its own zone, is inside them, and when the span it is in ends.
// A span runs on past midnight and into windows that meet it; hours that
// cover the whole week, as no hours do, have no end, a zero time.
func HoursEnd(hours string, now time.Time) (time.Time, bool, error) {
	w, err := parseHours(hours)
	if err != nil {
		return time.Time{}, false, err
	}
	// Minutes of the week count from Monday 00:00.
	start := (int(now.Weekday())+6)%7*minutesPerDay + now.Hour()*60 + now.Minute()
	if !w[start] {
		return time.Time{}, false, nil
	}
	minute := now.Truncate(time.Minute)
	for k := 1; k < minutesPerWeek; k++ {
		if !w[(start+k)%minutesPerWeek] {
			return minute.Add(time.Duration(k) * time.Minute), true, nil
		}
	}
	return time.Time{}, true, nil
}
