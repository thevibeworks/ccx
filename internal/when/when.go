// Package when writes times for people: in the zone of the machine, with
// the zone said. Transcripts store UTC; printed as stored, the same
// moment had two dates on two commands and no hint which was which.
//
// Machine output (JSON) does not use it: that stays RFC 3339 in UTC.
package when

import (
	"fmt"
	"time"
)

// Stamp is a moment that stands on its own: "2026-12-25 22:26 UTC-8".
func Stamp(t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	return Minute(t) + " " + Zone(t)
}

// Minute is a moment on a page that says its zone elsewhere (Zone).
func Minute(t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// HourMinute is the time of day alone, on a page that says the day.
func HourMinute(t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	return t.Local().Format("15:04")
}

// Second is Minute with the seconds.
func Second(t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

// Org is an inactive Org timestamp. Org has no zones; the header of the
// document says it.
func Org(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("[2006-01-02 Mon 15:04]")
}

// Clock is the time of day of one record, to the second.
func Clock(t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	return t.Local().Format("15:04:05")
}

// Day is the local calendar day.
func Day(t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	return t.Local().Format("2006-01-02")
}

// Zone is the offset local times have at t, so summer time is right:
// "UTC-8", "UTC+5:30".
func Zone(t time.Time) string {
	if t.IsZero() {
		t = time.Now()
	}
	_, offset := t.Local().Zone()
	if offset == 0 {
		return "UTC"
	}
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	h, m := offset/3600, offset%3600/60
	if m == 0 {
		return fmt.Sprintf("UTC%s%d", sign, h)
	}
	return fmt.Sprintf("UTC%s%d:%02d", sign, h, m)
}
