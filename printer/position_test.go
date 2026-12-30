package printer

import (
	"math"
	"testing"
)

func TestParsePosition(t *testing.T) {
	p, ok := ParsePosition("X:63.75 Y:110.00 Z:-0.05 E:0.00 Count X:5100 Y:8800 Z:-20")
	if !ok || p != (Position{63.75, 110, -0.05}) {
		t.Errorf("got %v %v", p, ok)
	}
	if _, ok := ParsePosition("T:20.0 /0.0 B:20.0 /0.0"); ok {
		t.Error("temperature line parsed as position")
	}
}

func TestParseFadeHeight(t *testing.T) {
	for line, want := range map[string]float64{"echo:Fade Height 10.00": 10, "echo:Fade Height OFF": 0, "Fade Height 5": 5} {
		got, ok := ParseFadeHeight(line)
		if !ok || got != want {
			t.Errorf("%q: %v %v", line, got, ok)
		}
	}
	if _, ok := ParseFadeHeight("echo:Bed Leveling ON"); ok {
		t.Error("parsed unrelated line")
	}
}

func TestBedHeightUnderNozzle(t *testing.T) {
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-12 }
	// Below 0 or with fade off the full correction applies.
	if !near(BedHeightUnderNozzle(-0.1, 0.3, 10), 0.2) || !near(BedHeightUnderNozzle(0.2, 0.3, 0), 0.5) {
		t.Error("full correction")
	}
	// At z=0.2 with fade 10, 98% of 0.3 applies.
	if !near(BedHeightUnderNozzle(0.2, 0.3, 10), 0.2+0.3*0.98) {
		t.Error("faded")
	}
}

func TestIsOK(t *testing.T) {
	for line, want := range map[string]bool{"ok": true, "ok T:20.0 /0.0": true, "okay": false, "echo:busy: processing": false} {
		if isOK(line) != want {
			t.Errorf("isOK(%q) != %v", line, want)
		}
	}
}
