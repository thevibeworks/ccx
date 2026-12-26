package when

import (
	"testing"
	"time"
)

func in(t *testing.T, name string, offset int) {
	t.Helper()
	old := time.Local
	time.Local = time.FixedZone(name, offset)
	t.Cleanup(func() { time.Local = old })
}

func TestTimesAreLocalAndSayTheirZone(t *testing.T) {
	at := time.Date(2026, 12, 26, 6, 26, 3, 0, time.UTC)
	for _, tt := range []struct {
		offset             int
		stamp, clock, zone string
	}{
		{-8 * 3600, "2026-12-25 22:26 UTC-8", "22:26:03", "UTC-8"},
		{5*3600 + 1800, "2026-12-26 11:56 UTC+5:30", "11:56:03", "UTC+5:30"},
		{0, "2026-12-26 06:26 UTC", "06:26:03", "UTC"},
	} {
		in(t, "x", tt.offset)
		if got := Stamp(at); got != tt.stamp {
			t.Errorf("Stamp = %q, want %q", got, tt.stamp)
		}
		if got := Clock(at); got != tt.clock {
			t.Errorf("Clock = %q, want %q", got, tt.clock)
		}
		if got := Zone(at); got != tt.zone {
			t.Errorf("Zone = %q, want %q", got, tt.zone)
		}
	}
}

func TestNoTimeIsNotADate(t *testing.T) {
	for _, got := range []string{Stamp(time.Time{}), Minute(time.Time{}), Clock(time.Time{}), Day(time.Time{})} {
		if got != "?" {
			t.Errorf("a missing time prints %q", got)
		}
	}
}
