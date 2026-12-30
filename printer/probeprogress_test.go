package printer

import (
	"testing"
	"time"
)

func TestParseProbePoint(t *testing.T) {
	cases := []struct {
		line     string
		n, total int
		ok       bool
	}{
		{"Probing mesh point 1/25.", 1, 25, true},
		{"Probing mesh point 25/25.\r", 25, 25, true},
		{"echo:Probing mesh point 3 / 49", 3, 49, true},
		{"Mesh invalidated. Probing mesh.", 0, 0, false},
		{"echo:busy: processing", 0, 0, false},
		{"Probing mesh point 0/25.", 0, 0, false},
		{"Probing mesh point 26/25.", 0, 0, false},
		{"Probing mesh point 1/0.", 0, 0, false},
	}
	for _, c := range cases {
		n, total, ok := ParseProbePoint(c.line)
		if n != c.n || total != c.total || ok != c.ok {
			t.Errorf("%q: got %d/%d %v, want %d/%d %v", c.line, n, total, ok, c.n, c.total, c.ok)
		}
	}
}

// Timings from a real run (session-20261125-094300.log).
func TestProbeProgressEstimate(t *testing.T) {
	t0 := time.Date(2026, 11, 25, 10, 2, 48, 215e6, time.Local)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }

	var p ProbeProgress
	for _, l := range []string{"Default storage slot 0 selected.", "Mesh invalidated. Probing mesh."} {
		if p.Feed(l, t0) {
			t.Fatalf("%q counted as progress", l)
		}
	}
	if p.Started() {
		t.Fatal("started before any progress line")
	}

	p.Feed("Probing mesh point 1/25.", at(0))
	if f, _, known := p.Estimate(at(3)); known || f != 0 {
		t.Fatalf("after point 1: f=%v known=%v", f, known)
	}

	p.Feed("Probing mesh point 2/25.", at(7.655))
	p.Feed("echo:busy: processing", at(9))
	p.Feed("Probing mesh point 3/25.", at(13.792))
	avg := p.AvgPerPoint()
	if avg < 6800*time.Millisecond || avg > 6900*time.Millisecond {
		t.Fatalf("avg = %v", avg)
	}
	// At point 3's announcement: 2 of 25 done, 23 points left.
	f, rem, known := p.Estimate(at(13.792))
	if !known || f != 2.0/25 || rem != 23*avg {
		t.Fatalf("at point 3: f=%v rem=%v known=%v", f, rem, known)
	}
	// Three seconds later the estimate has moved on smoothly.
	f2, rem2, _ := p.Estimate(at(16.792))
	if f2 <= f || rem2 != rem-3*time.Second {
		t.Fatalf("3s later: f=%v rem=%v", f2, rem2)
	}
	// Long after: within the current point the fraction stops at 3/25, and
	// the remaining time stops at 0.
	f3, rem3, _ := p.Estimate(at(1000))
	if f3 != 3.0/25 || rem3 < 0 {
		t.Fatalf("stalled: f=%v rem=%v", f3, rem3)
	}
}

func TestProbeProgressQuirks(t *testing.T) {
	t0 := time.Now()
	sec := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	var p ProbeProgress

	// Joined mid-run (first lines missed): the average starts there.
	p.Feed("Probing mesh point 5/25.", sec(0))
	p.Feed("Probing mesh point 6/25.", sec(6))
	if p.AvgPerPoint() != 6*time.Second {
		t.Fatalf("avg = %v", p.AvgPerPoint())
	}
	// A repeated line doesn't move the clock.
	p.Feed("Probing mesh point 6/25.", sec(9))
	if p.AvgPerPoint() != 6*time.Second {
		t.Fatalf("repeat changed avg: %v", p.AvgPerPoint())
	}
	// Skipped lines still average over the points covered.
	p.Feed("Probing mesh point 9/25.", sec(24))
	if p.AvgPerPoint() != 6*time.Second || p.Point != 9 {
		t.Fatalf("skip: point %d avg %v", p.Point, p.AvgPerPoint())
	}
	// Going backwards (a new run) restarts.
	p.Feed("Probing mesh point 1/25.", sec(100))
	if p.Point != 1 || p.AvgPerPoint() != 0 {
		t.Fatalf("restart: point %d avg %v", p.Point, p.AvgPerPoint())
	}
	// A different total restarts too.
	p.Feed("Probing mesh point 2/49.", sec(105))
	if p.Total != 49 || p.AvgPerPoint() != 0 {
		t.Fatalf("new total: %d avg %v", p.Total, p.AvgPerPoint())
	}
}
