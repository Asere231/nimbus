// Package cron reads five-field cron expressions and says when they fire.
//
// The format is the standard one Microsoft names for a scheduled Container
// Apps job: minute, hour, day of the month, month and day of the week,
// evaluated in UTC (learn.microsoft.com/azure/container-apps/jobs, read
// 2026-12-12). Each field is a comma-separated list of `*`, a value or a
// range, any of them with a step (`*/5`, `10-40/10`). Months and weekdays
// may be three-letter names, and Sunday is 0 or 7.
//
// What is not here is refused rather than guessed at: a seconds field, the
// `@daily` macros, and the `L`, `W`, `#` and `?` some other crons have.
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed expression: for each field, the values it allows.
type Schedule struct {
	minute, hour, day, month, weekday uint64
	// anyDay and anyWeekday are fields written as a star. When NEITHER is,
	// cron fires on a day matching either one, not both.
	anyDay, anyWeekday bool
}

type field struct {
	name     string
	min, max int
	names    []string // names[i] stands for min+i
}

var fields = [5]field{
	{"minute", 0, 59, nil},
	{"hour", 0, 23, nil},
	{"day of the month", 1, 31, nil},
	{"month", 1, 12, []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}},
	{"day of the week", 0, 7, []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}},
}

// Parse reads an expression, or says which field it cannot read.
func Parse(expr string) (Schedule, error) {
	parts := strings.Fields(expr)
	if len(parts) != len(fields) {
		return Schedule{}, fmt.Errorf("the cron expression %q has %d fields, and needs five: minute, hour, "+
			"day of the month, month, day of the week", expr, len(parts))
	}
	var sets [5]uint64
	for i, part := range parts {
		set, err := fields[i].parse(part)
		if err != nil {
			return Schedule{}, fmt.Errorf("the cron expression %q: %w", expr, err)
		}
		sets[i] = set
	}
	if sets[4]&(1<<7) != 0 { // 7 is Sunday as well
		sets[4] |= 1
	}
	return Schedule{
		minute: sets[0], hour: sets[1], day: sets[2], month: sets[3], weekday: sets[4],
		anyDay: strings.HasPrefix(parts[2], "*"), anyWeekday: strings.HasPrefix(parts[4], "*"),
	}, nil
}

func (f field) parse(s string) (uint64, error) {
	var set uint64
	for _, item := range strings.Split(s, ",") {
		span, stepText, stepped := strings.Cut(item, "/")
		step := 1
		if stepped {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("%q is not a step for the %s", stepText, f.name)
			}
			step = n
		}
		from, to := f.min, f.max
		if span != "*" {
			lowText, highText, ranged := strings.Cut(span, "-")
			low, err := f.value(lowText)
			if err != nil {
				return 0, err
			}
			from, to = low, low
			switch {
			case ranged:
				if to, err = f.value(highText); err != nil {
					return 0, err
				}
				if to < from {
					return 0, fmt.Errorf("the %s range %q runs backwards", f.name, span)
				}
			case stepped: // 5/15 starts at 5 and runs to the end
				to = f.max
			}
		}
		for v := from; v <= to; v += step {
			set |= 1 << v
		}
	}
	return set, nil
}

func (f field) value(s string) (int, error) {
	for i, name := range f.names {
		if strings.EqualFold(s, name) {
			return f.min + i, nil
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < f.min || n > f.max || s[0] == '+' || s[0] == '-' {
		return 0, fmt.Errorf("%q is not a %s (%d to %d)", s, f.name, f.min, f.max)
	}
	return n, nil
}

// Matches reports whether the schedule fires in the minute t is in.
func (s Schedule) Matches(t time.Time) bool {
	t = t.UTC()
	return s.minute&(1<<t.Minute()) != 0 && s.hour&(1<<t.Hour()) != 0 && s.matchesDay(t)
}

func (s Schedule) matchesDay(t time.Time) bool {
	if s.month&(1<<int(t.Month())) == 0 {
		return false
	}
	day, weekday := s.day&(1<<t.Day()) != 0, s.weekday&(1<<int(t.Weekday())) != 0
	if !s.anyDay && !s.anyWeekday {
		return day || weekday
	}
	return day && weekday
}

// horizon is how far Next looks. The rarest date there is, 29 February, can
// be eight years away (1896 to 1904, 2096 to 2104).
const horizon = 9 * 366

// Next is the first minute after t the schedule fires in, or the zero time
// when there is none (30 February).
func (s Schedule) Next(t time.Time) time.Time {
	t = t.UTC().Truncate(time.Minute).Add(time.Minute)
	for days := 0; days < horizon; days++ {
		if s.matchesDay(t) {
			for day := t.Day(); t.Day() == day; t = t.Add(time.Minute) {
				if s.Matches(t) {
					return t
				}
			}
			continue
		}
		t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
	}
	return time.Time{}
}
