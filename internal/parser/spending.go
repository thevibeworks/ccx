package parser

import "time"

// Spending is when a session's cost arose, in US dollars per quarter of an
// hour since 1970: every time zone's midnight falls between two of them. A
// session goes on for days, and its whole cost is not what it cost today.
type Spending map[int64]float64

const spendingSlot = 15 * 60 // seconds

func (s *Spending) Add(at time.Time, usd float64) {
	if usd <= 0 || at.IsZero() {
		return
	}
	if *s == nil {
		*s = Spending{}
	}
	(*s)[at.Unix()/spendingSlot] += usd
}

// Between is what was spent from one midnight, or full quarter, to another.
func (s Spending) Between(from, to time.Time) (usd float64) {
	for slot, spent := range s {
		if at := slot * spendingSlot; at >= from.Unix() && at < to.Unix() {
			usd += spent
		}
	}
	return usd
}

// With returns the spending of both, and changes neither.
func (s Spending) With(other Spending) Spending {
	if len(other) == 0 {
		return s
	}
	sum := make(Spending, len(s)+len(other))
	for _, part := range []Spending{s, other} {
		for slot, usd := range part {
			sum[slot] += usd
		}
	}
	return sum
}

// ByDay adds what was spent since a midnight to the day it was spent on, in
// that midnight's time zone, as YYYY-MM-DD.
func (s Spending) ByDay(since time.Time, days map[string]float64) {
	for slot, usd := range s {
		if at := slot * spendingSlot; at >= since.Unix() {
			days[time.Unix(at, 0).In(since.Location()).Format(time.DateOnly)] += usd
		}
	}
}
