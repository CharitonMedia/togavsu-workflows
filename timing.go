package workflows

import (
	"strconv"
	"strings"
	"time"
)

// Timing: offsets in business or calendar days from a milestone date, using the
// firm's business_weekdays and federal_holidays module settings.

// dayCalendar is the firm's business-day rules.
type dayCalendar struct {
	Weekdays map[time.Weekday]bool
	Holiday  map[string]bool // YYYY-MM-DD
}

// parseWeekdays reads "1,2,3,4,5" (ISO: 1=Monday … 7=Sunday) into Go weekdays.
func parseWeekdays(s string) map[time.Weekday]bool {
	out := map[time.Weekday]bool{}
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < one || n > (ten-three) {
			continue
		}
		// ISO Monday=1 … Sunday=7 → Go Monday=1 … Sunday=0.
		if n == ten-three {
			out[time.Sunday] = true
		} else {
			out[time.Weekday(n)] = true
		}
	}
	if len(out) == zero {
		out[time.Monday] = true
		out[time.Tuesday] = true
		out[time.Wednesday] = true
		out[time.Thursday] = true
		out[time.Friday] = true
	}
	return out
}

// parseHolidays reads comma-separated YYYY-MM-DD dates.
func parseHolidays(s string) map[string]bool {
	out := map[string]bool{}
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, err := time.Parse(time.DateOnly, p); err != nil {
			continue
		}
		out[p] = true
	}
	return out
}

func (c dayCalendar) businessDay(d time.Time) bool {
	day := time.Date(d.Year(), d.Month(), d.Day(), zero, zero, zero, zero, time.UTC)
	if !c.Weekdays[day.Weekday()] {
		return false
	}
	return !c.Holiday[day.Format(time.DateOnly)]
}

// addCalendarDays returns start plus n calendar days (date-only, UTC noon avoided).
func addCalendarDays(start time.Time, n int) time.Time {
	d := time.Date(start.Year(), start.Month(), start.Day(), zero, zero, zero, zero, time.UTC)
	return d.AddDate(zero, zero, n)
}

// addBusinessDays advances (or retreats) n business days from start, skipping
// weekends outside business_weekdays and every federal_holidays date.
func addBusinessDays(start time.Time, n int, cal dayCalendar) time.Time {
	d := time.Date(start.Year(), start.Month(), start.Day(), zero, zero, zero, zero, time.UTC)
	if n == zero {
		return d
	}
	step := one
	remain := n
	if n < zero {
		step = -one
		remain = -n
	}
	for remain > zero {
		d = d.AddDate(zero, zero, step)
		if cal.businessDay(d) {
			remain--
		}
	}
	return d
}

// dueOn computes the due date for a step from a milestone date and offset.
func dueOn(milestone time.Time, offsetDays int, unit string, cal dayCalendar) time.Time {
	switch unit {
	case "calendar":
		return addCalendarDays(milestone, offsetDays)
	default:
		return addBusinessDays(milestone, offsetDays, cal)
	}
}

// parseDateOnly reads a DATE or RFC3339 date prefix into a UTC date.
func parseDateOnly(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, unprocessable("date is required", nil)
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return time.Date(t.Year(), t.Month(), t.Day(), zero, zero, zero, zero, time.UTC), nil
	}
	if len(s) >= ten {
		if t, err := time.Parse(time.DateOnly, s[:ten]); err == nil {
			return t, nil
		}
	}
	return time.Time{}, unprocessable("date must be YYYY-MM-DD", nil)
}
