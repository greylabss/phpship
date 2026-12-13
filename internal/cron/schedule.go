// Package cron schedules project jobs (cron expressions plus a job runner)
// and the worker process type. Cron handling here covers parsing and the
// scheduler; HTTP lives in the api package.
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed cron expression or an @every interval.
type Schedule struct {
	fields [5]bitset // minute hour dom month dow; nil when every > 0
	every  time.Duration
	// domStar/dowStar record a literal "*" day field for the OR rule.
	domStar bool
	dowStar bool
}

type bitset map[int]bool

var (
	monthNames = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
		"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
	dowNames = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}
	bounds   = [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
)

// Parse understands five-field cron plus @yearly, @monthly, @weekly, @daily,
// @hourly and @every <duration>.
func Parse(expr string) (Schedule, error) {
	expr = strings.ToLower(strings.TrimSpace(expr))
	switch {
	case strings.HasPrefix(expr, "@every "):
		d, err := time.ParseDuration(strings.TrimSpace(strings.TrimPrefix(expr, "@every ")))
		if err != nil || d < time.Minute {
			return Schedule{}, fmt.Errorf("bad @every interval (minimum 1m)")
		}
		return Schedule{every: d}, nil
	case expr == "@yearly" || expr == "@annually":
		expr = "0 0 1 1 *"
	case expr == "@monthly":
		expr = "0 0 1 * *"
	case expr == "@weekly":
		expr = "0 0 * * 0"
	case expr == "@daily" || expr == "@midnight":
		expr = "0 0 * * *"
	case expr == "@hourly":
		expr = "0 * * * *"
	case strings.HasPrefix(expr, "@"):
		return Schedule{}, fmt.Errorf("unknown schedule %q", expr)
	}
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return Schedule{}, fmt.Errorf("schedule wants 5 fields, got %d", len(parts))
	}
	var s Schedule
	for i, part := range parts {
		names := map[string]int{}
		if i == 3 {
			names = monthNames
		}
		if i == 4 {
			names = dowNames
		}
		set, err := parseField(part, bounds[i][0], bounds[i][1], names)
		if err != nil {
			return Schedule{}, fmt.Errorf("field %d: %v", i+1, err)
		}
		s.fields[i] = set
	}
	if s.fields[4][7] { // Sunday is both 0 and 7.
		s.fields[4][0] = true
	}
	s.domStar = parts[2] == "*"
	s.dowStar = parts[4] == "*"
	return s, nil
}

func parseField(field string, lo, hi int, names map[string]int) (bitset, error) {
	set := bitset{}
	for _, alt := range strings.Split(field, ",") {
		alt = strings.TrimSpace(alt)
		step := 1
		if cut, stepStr, ok := strings.Cut(alt, "/"); ok {
			alt = cut
			n, err := strconv.Atoi(stepStr)
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("bad step in %q", field)
			}
			step = n
		}
		start, end := lo, hi
		if alt != "" && alt != "*" {
			if cut, endStr, ok := strings.Cut(alt, "-"); ok {
				a, err := value(cut, lo, hi, names)
				if err != nil {
					return nil, err
				}
				b, err := value(endStr, lo, hi, names)
				if err != nil {
					return nil, err
				}
				if a > b {
					return nil, fmt.Errorf("reversed range in %q", field)
				}
				start, end = a, b
			} else {
				a, err := value(alt, lo, hi, names)
				if err != nil {
					return nil, err
				}
				if step != 1 {
					start, end = a, hi // "5/10" means 5-max/10.
				} else {
					start, end = a, a
				}
			}
		}
		for v := start; v <= end; v += step {
			set[v] = true
		}
	}
	if len(set) == 0 {
		return nil, fmt.Errorf("empty field %q", field)
	}
	return set, nil
}

func value(s string, lo, hi int, names map[string]int) (int, error) {
	if v, ok := names[strings.ToLower(s)]; ok {
		return v, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < lo || v > hi {
		return 0, fmt.Errorf("%q out of range %d-%d", s, lo, hi)
	}
	return v, nil
}

// Next returns the first run strictly after the given time.
func (s Schedule) Next(after time.Time) (time.Time, error) {
	if s.every > 0 {
		return after.Add(s.every), nil
	}
	t := after.Add(time.Minute).Truncate(time.Minute)
	end := after.AddDate(5, 0, 0)
	for !t.After(end) {
		if !s.fields[3][int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !s.dayMatch(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !s.fields[1][t.Hour()] {
			t = t.Add(time.Hour).Truncate(time.Hour)
			continue
		}
		if !s.fields[0][t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t, nil
	}
	return time.Time{}, fmt.Errorf("no run in the next 5 years")
}

// dayMatch applies cron's OR rule: when both day fields are restricted
// (not a literal "*"), either may match; a lone "*" defers to the other.
func (s Schedule) dayMatch(t time.Time) bool {
	switch {
	case s.domStar && s.dowStar:
		return true
	case s.domStar:
		return s.fields[4][int(t.Weekday())]
	case s.dowStar:
		return s.fields[2][t.Day()]
	default:
		return s.fields[2][t.Day()] || s.fields[4][int(t.Weekday())]
	}
}
