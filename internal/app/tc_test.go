package app

import (
	"testing"
	"time"

	"chessinkaiju/internal/match"
)

func TestParseTC(t *testing.T) {
	ok := map[string]match.TimeControl{
		"5+3":    {Base: 5 * time.Minute, Inc: 3 * time.Second},
		"0.5+0":  {Base: 30 * time.Second},
		"5+0d3":  {Base: 5 * time.Minute, Delay: 3 * time.Second},
		"15+2d5": {Base: 15 * time.Minute, Inc: 2 * time.Second, Delay: 5 * time.Second},
	}
	for s, want := range ok {
		if got, err := ParseTC(s); err != nil || got != want {
			t.Errorf("ParseTC(%q) = %+v, %v; want %+v", s, got, err, want)
		}
	}
	for _, s := range []string{"", "5", "5+", "0+0", "181+0", "5+61", "5+0d", "5+0d61", "5+0dx", "5+-1", "5+0d-1"} {
		if _, err := ParseTC(s); err == nil {
			t.Errorf("ParseTC(%q) accepted", s)
		}
	}
}
