package mobile

import (
	"testing"
	"time"
)

// ADR-092: idle needs the screen off AND the mesh unused, both for IdleAfter.
func TestShouldIdle(t *testing.T) {
	now := time.Now()
	long := now.Add(-IdleAfter - time.Second)
	short := now.Add(-time.Minute)
	cases := []struct {
		name              string
		on                bool
		screenSince, last time.Time
		stay, want        bool
	}{
		{"screen off and quiet for long enough", false, long, long, false, true},
		{"screen on", true, long, long, false, false},
		{"screen only just off", false, short, long, false, false},
		{"traffic a minute ago", false, long, short, false, false},
		{"stay connected", false, long, long, true, false},
	}
	for _, c := range cases {
		if got := shouldIdle(now, c.on, c.screenSince, c.last, c.stay); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
