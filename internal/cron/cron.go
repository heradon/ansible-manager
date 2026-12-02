// Package cron implements the subset of cron expressions needed by the
// scheduler (five fields, lists, ranges and steps).
package cron

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Schedule struct {
	Minute, Hour, DayOfMonth, Month, DayOfWeek map[int]bool
}

var monthNames = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}

var dayNames = map[string]int{
	"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
}

// Parse parses a standard five-field cron expression.
func Parse(expr string) (*Schedule, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron expression must have 5 fields (minute hour day-of-month month day-of-week), got %d", len(fields))
	}
	minute, err := parseField(fields[0], 0, 59, nil)
	if err != nil {
		return nil, fmt.Errorf("minute: %w", err)
	}
	hour, err := parseField(fields[1], 0, 23, nil)
	if err != nil {
		return nil, fmt.Errorf("hour: %w", err)
	}
	dom, err := parseField(fields[2], 1, 31, nil)
	if err != nil {
		return nil, fmt.Errorf("day of month: %w", err)
	}
	month, err := parseField(fields[3], 1, 12, monthNames)
	if err != nil {
		return nil, fmt.Errorf("month: %w", err)
	}
	dow, err := parseField(fields[4], 0, 7, dayNames)
	if err != nil {
		return nil, fmt.Errorf("day of week: %w", err)
	}
	if dow[7] {
		dow[0] = true
		delete(dow, 7)
	}
	return &Schedule{Minute: minute, Hour: hour, DayOfMonth: dom, Month: month, DayOfWeek: dow}, nil
}

func parseField(raw string, min, max int, names map[string]int) (map[int]bool, error) {
	out := map[int]bool{}
	if raw == "" {
		return nil, errors.New("empty field")
	}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(strings.ToLower(part))
		if part == "" {
			return nil, errors.New("empty list element")
		}
		step := 1
		base := part
		if strings.Contains(part, "/") {
			bits := strings.Split(part, "/")
			if len(bits) != 2 {
				return nil, fmt.Errorf("invalid step %q", part)
			}
			base = bits[0]
			n, err := strconv.Atoi(bits[1])
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("invalid step in %q", part)
			}
			step = n
		}
		lo, hi := min, max
		switch {
		case base == "*" || base == "?":
			// keep full range
		case strings.Contains(base, "-"):
			bits := strings.Split(base, "-")
			if len(bits) != 2 {
				return nil, fmt.Errorf("invalid range %q", base)
			}
			var err error
			lo, err = atom(bits[0], names)
			if err != nil {
				return nil, err
			}
			hi, err = atom(bits[1], names)
			if err != nil {
				return nil, err
			}
			if hi < lo {
				return nil, fmt.Errorf("range %q is reversed", base)
			}
		default:
			v, err := atom(base, names)
			if err != nil {
				return nil, err
			}
			lo, hi = v, v
		}
		if lo < min || hi > max {
			return nil, fmt.Errorf("value out of range %d-%d in %q", min, max, part)
		}
		for i := lo; i <= hi; i += step {
			out[i] = true
		}
	}
	if len(out) == 0 {
		return nil, errors.New("field matches no values")
	}
	return out, nil
}

func atom(s string, names map[string]int) (int, error) {
	if names != nil {
		if v, ok := names[s]; ok {
			return v, nil
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q", s)
	}
	return n, nil
}

// Next returns the first matching instant strictly after t.
func (s *Schedule) Next(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	t = t.In(loc).Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if !s.Month[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc)
			continue
		}
		if !s.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
			continue
		}
		if !s.Hour[t.Hour()] {
			t = t.Truncate(time.Hour).Add(time.Hour)
			continue
		}
		if !s.Minute[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}

func (s *Schedule) dayMatches(t time.Time) bool {
	domMatch := s.DayOfMonth[t.Day()]
	dowMatch := s.DayOfWeek[int(t.Weekday())]
	domStar := len(s.DayOfMonth) == 31
	dowStar := len(s.DayOfWeek) == 7
	if domStar && dowStar {
		return true
	}
	if domStar {
		return dowMatch
	}
	if dowStar {
		return domMatch
	}
	// Standard cron semantics: if both are restricted, either may match.
	return domMatch || dowMatch
}

// NextCron parses expr and returns the next occurrence.
func NextCron(expr string, from time.Time, loc *time.Location) (time.Time, error) {
	s, err := Parse(expr)
	if err != nil {
		return time.Time{}, err
	}
	next := s.Next(from, loc)
	if next.IsZero() {
		return time.Time{}, errors.New("cron expression has no occurrence in the next five years")
	}
	return next, nil
}

// Validate checks an expression.
func Validate(expr string) error {
	_, err := Parse(expr)
	return err
}
