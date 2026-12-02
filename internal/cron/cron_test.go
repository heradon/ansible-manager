package cron

import (
	"testing"
	"time"
)

func TestDailyNext(t *testing.T) {
	loc := time.UTC
	from := time.Date(2026, 1, 1, 12, 30, 0, 0, loc)
	next, err := NextCron("0 2 * * *", from, loc)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 1, 2, 2, 0, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("got %s, want %s", next, want)
	}
}

func TestWeeklyAndRange(t *testing.T) {
	loc := time.UTC
	// 2026-01-01 is a Thursday.
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)
	next, err := NextCron("30 6 * * 1-5", from, loc)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 1, 1, 6, 30, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("got %s, want %s", next, want)
	}
	// No weekend firing.
	next, err = NextCron("0 0 * * 0", time.Date(2026, 1, 2, 0, 0, 0, 0, loc), loc)
	if err != nil {
		t.Fatal(err)
	}
	if next.Weekday() != time.Sunday {
		t.Fatalf("expected Sunday, got %s", next.Weekday())
	}
}

func TestTimezone(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("tzdata not available")
	}
	from := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	next, err := NextCron("0 3 * * *", from, loc)
	if err != nil {
		t.Fatal(err)
	}
	if next.Hour() != 3 || next.Location() != loc {
		t.Fatalf("unexpected next time: %s", next)
	}
}

func TestInvalidExpressions(t *testing.T) {
	for _, expr := range []string{"", "* * *", "60 * * * *", "* 24 * * *", "*/0 * * * *", "x * * * *"} {
		if _, err := Parse(expr); err == nil {
			t.Fatalf("invalid expression %q accepted", expr)
		}
	}
}
