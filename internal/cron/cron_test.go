package cron

import (
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestNext(t *testing.T) {
	// 2026-12-12 is a Saturday.
	for _, c := range []struct{ expr, after, want string }{
		// Microsoft's own five examples.
		{"*/5 * * * *", "2026-12-12 10:03", "2026-12-12 10:05"},
		{"0 */2 * * *", "2026-12-12 10:00", "2026-12-12 12:00"},
		{"0 0 * * *", "2026-12-12 10:00", "2026-12-13 00:00"},
		{"0 0 * * 0", "2026-12-13 00:00", "2026-12-20 00:00"},
		{"0 0 1 * *", "2026-12-12 10:00", "2027-01-01 00:00"},

		{"*/1 * * * *", "2026-12-12 23:59", "2026-12-13 00:00"},
		{"15,45 9-11 * * *", "2026-12-12 09:20", "2026-12-12 09:45"},
		{"15,45 9-11 * * *", "2026-12-12 11:45", "2026-12-13 09:15"},
		{"10-40/15 * * * *", "2026-12-12 10:26", "2026-12-12 10:40"},
		{"50/5 * * * *", "2026-12-12 10:50", "2026-12-12 10:55"},
		{"0 0 * FEB mon", "2026-12-12 10:00", "2027-02-01 00:00"},
		{"0 0 * * 7", "2026-12-12 10:00", "2026-12-13 00:00"},
		{"0 0 * * fri-7", "2026-12-12 10:00", "2026-12-13 00:00"},
		// A day AND a weekday: either will do.
		{"0 0 15 * mon", "2026-12-12 10:00", "2026-12-14 00:00"},
		{"0 0 15 * mon", "2026-12-14 10:00", "2026-12-15 00:00"},
		// One of them a star: the other alone decides.
		{"0 0 15 * *", "2026-12-12 10:00", "2026-12-15 00:00"},
		{"0 0 29 2 *", "2026-12-12 10:00", "2028-02-29 00:00"},
		{"0 0 29 2 *", "2096-03-01 00:00", "2104-02-29 00:00"},
	} {
		s, err := Parse(c.expr)
		if err != nil {
			t.Errorf("%s: %v", c.expr, err)
			continue
		}
		got := s.Next(at(c.after))
		if !got.Equal(at(c.want)) {
			t.Errorf("%s after %s: got %s, want %s", c.expr, c.after, got, c.want)
		}
		if !s.Matches(got.Add(30 * time.Second)) {
			t.Errorf("%s does not match the minute Next gave, %s", c.expr, got)
		}
	}
}

func TestTheClockIsUTC(t *testing.T) {
	s, _ := Parse("0 6 * * *")
	mexico := time.FixedZone("CST", -6*3600)
	if !s.Matches(time.Date(2026, 12, 12, 0, 0, 0, 0, mexico)) {
		t.Error("06:00 UTC, written in another zone, does not match")
	}
	if s.Matches(time.Date(2026, 12, 12, 6, 0, 0, 0, mexico)) {
		t.Error("06:00 in another zone matches")
	}
}

func TestADateThatNeverComes(t *testing.T) {
	s, err := Parse("0 0 30 2 *")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Next(at("2026-12-12 10:00")); !got.IsZero() {
		t.Errorf("30 February is on %s", got)
	}
}

func TestWhatIsRefused(t *testing.T) {
	for _, expr := range []string{
		"", "* * * *", "0 * * * * *", "@daily", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * 32 * *",
		"* * * 13 *", "* * * * 8", "*/0 * * * *", "*/x * * * *", "5-1 * * * *", "a * * * *", "* * * foo *",
		"1,,2 * * * *", "-1 * * * *", "+1 * * * *", "* * L * *", "* * ? * *", "1- * * * *", "*-5 * * * *",
	} {
		if _, err := Parse(expr); err == nil {
			t.Errorf("%q was accepted", expr)
		}
	}
}
