package main

import (
	"math"
	"testing"
)

func TestTempRange(t *testing.T) {
	cases := []struct {
		name             string
		samples          []tempSample
		lo, hi, wantStep float64
	}{
		{"empty", nil, 0, 60, 10},
		{"hotend heating", []tempSample{{current: 22, target: 210}, {current: 150, target: 210}}, 0, 250, 50},
		{"bed", []tempSample{{current: 58.7, target: 60}}, 0, 70, 10},
		{"unknown target", []tempSample{{current: 30, target: math.NaN()}}, 0, 60, 10},
	}
	for _, c := range cases {
		lo, hi, step := tempRange(c.samples)
		if lo != c.lo || hi != c.hi || step != c.wantStep {
			t.Errorf("%s: got %v..%v step %v, want %v..%v step %v", c.name, lo, hi, step, c.lo, c.hi, c.wantStep)
		}
	}
}
