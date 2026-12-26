package trace

import "testing"

func TestParseAddress(t *testing.T) {
	for in, want := range map[string]Address{"3": {3, 0}, "3.4": {3, 4}, "#12.1": {12, 1}} {
		if got, err := ParseAddress(in); err != nil || got != want {
			t.Errorf("%q = %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0", "3.0", "3.", "x", "3.4.5", "-1", "c1"} {
		if got, err := ParseAddress(in); err == nil {
			t.Errorf("%q must not parse, got %v", in, got)
		}
	}
}
