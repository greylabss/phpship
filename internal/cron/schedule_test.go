package cron

import (
	"testing"
	"time"
)

func mustParse(t *testing.T, expr string) Schedule {
	t.Helper()
	s, err := Parse(expr)
	if err != nil {
		t.Fatalf("parse %q: %v", expr, err)
	}
	return s
}

func TestNext(t *testing.T) {
	utc := time.UTC
	// Wednesday 2026-06-10 12:34:56 UTC.
	after := time.Date(2026, 6, 10, 12, 34, 56, 0, utc)
	cases := []struct {
		expr string
		want time.Time
	}{
		{"* * * * *", time.Date(2026, 6, 10, 12, 35, 0, 0, utc)},
		{"*/15 * * * *", time.Date(2026, 6, 10, 12, 45, 0, 0, utc)},
		{"0 * * * *", time.Date(2026, 6, 10, 13, 0, 0, 0, utc)},
		{"0 0 * * *", time.Date(2026, 6, 11, 0, 0, 0, 0, utc)},
		{"0 0 11 * *", time.Date(2026, 6, 11, 0, 0, 0, 0, utc)},
		{"0 0 * * THU", time.Date(2026, 6, 11, 0, 0, 0, 0, utc)},
		{"0 0 * * 7", time.Date(2026, 6, 14, 0, 0, 0, 0, utc)}, // Sunday by 7
		{"0 0 1 JAN *", time.Date(2027, 1, 1, 0, 0, 0, 0, utc)},
		{"@hourly", time.Date(2026, 6, 10, 13, 0, 0, 0, utc)},
		{"@daily", time.Date(2026, 6, 11, 0, 0, 0, 0, utc)},
		{"@weekly", time.Date(2026, 6, 14, 0, 0, 0, 0, utc)},
		{"@monthly", time.Date(2026, 7, 1, 0, 0, 0, 0, utc)},
		{"@yearly", time.Date(2027, 1, 1, 0, 0, 0, 0, utc)},
	}
	for _, tc := range cases {
		next, err := mustParse(t, tc.expr).Next(after)
		if err != nil {
			t.Fatalf("%s: %v", tc.expr, err)
		}
		if !next.Equal(tc.want) {
			t.Fatalf("%s: got %s want %s", tc.expr, next, tc.want)
		}
	}
	// "30 12" already passed today -> tomorrow.
	next, _ := mustParse(t, "30 12 * * *").Next(after)
	if want := time.Date(2026, 6, 11, 12, 30, 0, 0, utc); !next.Equal(want) {
		t.Fatalf("past time: got %s want %s", next, want)
	}
	// Strictly after: exact boundary moves to the next slot.
	at := time.Date(2026, 6, 10, 13, 0, 0, 0, utc)
	next, _ = mustParse(t, "0 * * * *").Next(at)
	if want := time.Date(2026, 6, 10, 14, 0, 0, 0, utc); !next.Equal(want) {
		t.Fatalf("boundary: got %s", next)
	}
	// Lists and ranges.
	next, _ = mustParse(t, "0 9-17 * * MON-FRI").Next(after)
	if want := time.Date(2026, 6, 10, 13, 0, 0, 0, utc); !next.Equal(want) {
		t.Fatalf("range: got %s", next)
	}
	sat := time.Date(2026, 6, 13, 12, 0, 0, 0, utc) // Saturday
	next, _ = mustParse(t, "0 9 * * MON-FRI").Next(sat)
	if want := time.Date(2026, 6, 15, 9, 0, 0, 0, utc); !next.Equal(want) {
		t.Fatalf("weekday skip: got %s", next)
	}
}

func TestDayORRule(t *testing.T) {
	utc := time.UTC
	// Friday 2026-06-12 12:00. dom=13 restricted, dow=FRI restricted:
	// Friday matches via dow even though dom is tomorrow.
	fri := time.Date(2026, 6, 12, 12, 0, 0, 0, utc)
	next, err := mustParse(t, "0 0 13 * FRI").Next(fri)
	if err != nil {
		t.Fatal(err)
	}
	// Next midnight that is the 13th OR a Friday: Sat 13th.
	if want := time.Date(2026, 6, 13, 0, 0, 0, 0, utc); !next.Equal(want) {
		t.Fatalf("OR: got %s want %s", next, want)
	}
	// Only dom restricted: dow "*" defers.
	next, err = mustParse(t, "0 0 13 * *").Next(fri)
	if err != nil || !next.Equal(time.Date(2026, 6, 13, 0, 0, 0, 0, utc)) {
		t.Fatalf("dom only: %s %v", next, err)
	}
}

func TestEvery(t *testing.T) {
	after := time.Date(2026, 6, 10, 12, 34, 56, 0, time.UTC)
	next, err := mustParse(t, "@every 1h30m").Next(after)
	if err != nil {
		t.Fatal(err)
	}
	if want := after.Add(90 * time.Minute); !next.Equal(want) {
		t.Fatalf("every: got %s", next)
	}
}

func TestParseErrors(t *testing.T) {
	for _, bad := range []string{
		"", "* * * *", "* * * * * *", "*/0 * * * *", "61 * * * *",
		"* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8",
		"5-1 * * * *", "nope", "@reboot", "@every 30s", "@every banana",
		"* * * JANUARY *",
	} {
		if _, err := Parse(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestImpossible(t *testing.T) {
	// Feb 30 never happens.
	s := mustParse(t, "0 0 30 2 *")
	start := time.Now()
	_, err := s.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err == nil {
		t.Fatal("found Feb 30")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("took %s", elapsed)
	}
}
