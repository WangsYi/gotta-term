package workflow

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// CronExpr represents a parsed 5-field cron expression (minute hour dom month dow).
type CronExpr struct {
	Raw            string
	Minutes        [60]bool
	Hours          [24]bool
	DaysOfMonth    [32]bool // 1..31
	Months         [13]bool // 1..12
	DaysOfWeek     [7]bool  // 0=Sun..6=Sat
	domWild        bool
	dowWild        bool
}

var monthNames = map[string]int{
	"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
	"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
}

var dowNames = map[string]int{
	"SUN": 0, "MON": 1, "TUE": 2, "WED": 3, "THU": 4, "FRI": 5, "SAT": 6,
}

// ParseCron parses a standard 5-field cron expression (`min hour dom month dow`).
func ParseCron(expr string) (*CronExpr, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron: expected 5 fields, got %d in %q", len(fields), expr)
	}
	c := &CronExpr{Raw: strings.TrimSpace(expr)}

	mins, _, err := parseCronField(fields[0], 0, 59, nil, false)
	if err != nil {
		return nil, fmt.Errorf("cron minute: %w", err)
	}
	for _, v := range mins {
		c.Minutes[v] = true
	}

	hours, _, err := parseCronField(fields[1], 0, 23, nil, false)
	if err != nil {
		return nil, fmt.Errorf("cron hour: %w", err)
	}
	for _, v := range hours {
		c.Hours[v] = true
	}

	doms, domWild, err := parseCronField(fields[2], 1, 31, nil, false)
	if err != nil {
		return nil, fmt.Errorf("cron dom: %w", err)
	}
	c.domWild = domWild
	for _, v := range doms {
		c.DaysOfMonth[v] = true
	}

	months, _, err := parseCronField(fields[3], 1, 12, monthNames, false)
	if err != nil {
		return nil, fmt.Errorf("cron month: %w", err)
	}
	for _, v := range months {
		c.Months[v] = true
	}

	dows, dowWild, err := parseCronField(fields[4], 0, 7, dowNames, true)
	if err != nil {
		return nil, fmt.Errorf("cron dow: %w", err)
	}
	c.dowWild = dowWild
	for _, v := range dows {
		c.DaysOfWeek[v%7] = true
	}

	return c, nil
}

func parseCronField(field string, minVal, maxVal int, names map[string]int, wrapSeven bool) ([]int, bool, error) {
	field = strings.TrimSpace(field)
	if field == "" {
		return nil, false, fmt.Errorf("empty field")
	}
	if field == "*" {
		out := make([]int, 0, maxVal-minVal+1)
		for i := minVal; i <= maxVal; i++ {
			out = append(out, i)
		}
		return out, true, nil
	}

	var out []int
	parts := strings.Split(field, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, false, fmt.Errorf("empty list element")
		}
		rangePart, stepPart, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(strings.TrimSpace(stepPart))
			if err != nil || n <= 0 {
				return nil, false, fmt.Errorf("invalid step %q", stepPart)
			}
			step = n
		}

		var lo, hi int
		rangePart = strings.TrimSpace(rangePart)
		if rangePart == "*" {
			lo, hi = minVal, maxVal
		} else if a, b, hasRange := strings.Cut(rangePart, "-"); hasRange {
			var err error
			lo, err = parseCronValue(a, minVal, maxVal, names)
			if err != nil {
				return nil, false, err
			}
			hi, err = parseCronValue(b, minVal, maxVal, names)
			if err != nil {
				return nil, false, err
			}
			if lo > hi {
				return nil, false, fmt.Errorf("inverted range %d-%d", lo, hi)
			}
		} else {
			v, err := parseCronValue(rangePart, minVal, maxVal, names)
			if err != nil {
				return nil, false, err
			}
			lo = v
			if hasStep {
				hi = maxVal
			} else {
				hi = v
			}
		}

		for v := lo; v <= hi; v += step {
			if wrapSeven && v == 7 {
				out = append(out, 0)
			} else {
				out = append(out, v)
			}
		}
	}
	return out, false, nil
}

func parseCronValue(tok string, minVal, maxVal int, names map[string]int) (int, error) {
	tok = strings.TrimSpace(tok)
	if names != nil {
		if v, ok := names[strings.ToUpper(tok)]; ok {
			return v, nil
		}
	}
	v, err := strconv.Atoi(tok)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q", tok)
	}
	if v < minVal || v > maxVal {
		return 0, fmt.Errorf("value %d out of range [%d..%d]", v, minVal, maxVal)
	}
	return v, nil
}

// matchesDay checks standard cron DOM/DOW semantics: when both fields are
// restricted, a date matches if EITHER matches; otherwise BOTH must match.
func (c *CronExpr) matchesDay(t time.Time) bool {
	domOK := c.DaysOfMonth[t.Day()]
	dowOK := c.DaysOfWeek[int(t.Weekday())]
	if !c.domWild && !c.dowWild {
		return domOK || dowOK
	}
	return domOK && dowOK
}

// Next returns the next time strictly after from matching c.
func (c *CronExpr) Next(from time.Time) (time.Time, error) {
	if c == nil {
		return time.Time{}, fmt.Errorf("cron: nil expression")
	}
	// Start at the next whole minute after from in from's location.
	t := from.Truncate(time.Minute).Add(time.Minute)
	// Bound search to 4 years (+ 1 day for leap years).
	limit := t.Add(4*366*24*time.Hour)
	for !t.After(limit) {
		if !c.Months[int(t.Month())] {
			// Jump to first minute of next month.
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !c.matchesDay(t) {
			// Jump to midnight of next day.
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !c.Hours[t.Hour()] {
			// Jump to next hour.
			t = t.Add(time.Duration(60-t.Minute()) * time.Minute)
			continue
		}
		if !c.Minutes[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t, nil
	}
	return time.Time{}, fmt.Errorf("cron: no match found within 4 years for %q", c.Raw)
}

// NextRun parses s.CronExpr and evaluates the next scheduled trigger strictly
// after from in s.Timezone (an IANA timezone name; empty/"Local" uses time.Local).
func (s Schedule) NextRun(from time.Time) (time.Time, error) {
	expr, err := ParseCron(s.CronExpr)
	if err != nil {
		return time.Time{}, err
	}
	loc := time.Local
	tz := strings.TrimSpace(s.Timezone)
	if tz != "" && !strings.EqualFold(tz, "local") {
		loaded, err := time.LoadLocation(tz)
		if err != nil {
			return time.Time{}, fmt.Errorf("cron timezone %q: %w", tz, err)
		}
		loc = loaded
	}
	return expr.Next(from.In(loc))
}
