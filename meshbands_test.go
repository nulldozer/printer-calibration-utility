package main

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

func TestNewBandScale(t *testing.T) {
	cases := []struct {
		maxAbs float64
		step   float64
		k      int
	}{
		{0, 0.01, 1},
		{0.03, 0.01, 3},
		{0.05, 0.01, 5},
		{0.051, 0.02, 3},
		{0.12, 0.025, 5},
		{0.3, 0.1, 3},
		{0.9, 0.2, 5},
		{100, 5, 5},
	}
	for _, c := range cases {
		b := newBandScale(c.maxAbs)
		if b.Step != c.step || b.K != c.k {
			t.Errorf("newBandScale(%v) = %+v, want step %v k %v", c.maxAbs, b, c.step, c.k)
		}
	}
}

func TestBandIndexing(t *testing.T) {
	b := bandScale{Step: 0.05, K: 2} // bands: [-0.1,-0.05) [-0.05,0) [0,0.05) [0.05,0.1)
	cases := map[float64]int{-1: 0, -0.1: 0, -0.07: 0, -0.05: 1, -0.01: 1, 0: 2, 0.049: 2, 0.05: 3, 0.15: 3}
	for z, want := range cases {
		if got := b.Band(z); got != want {
			t.Errorf("Band(%v) = %d, want %d", z, got, want)
		}
	}
	lo, hi := b.Bounds(1)
	if math.Abs(lo+0.05) > 1e-12 || hi != 0 {
		t.Errorf("Bounds(1) = %v %v", lo, hi)
	}
	// Symmetric: colours of mirrored bands come from mirrored ramp positions.
	if b.Colour(0) == b.Colour(3) {
		t.Error("ends should differ")
	}
}

func TestRampHasNoRed(t *testing.T) {
	for i := 0; i <= 100; i++ {
		c := rampColour(float64(i) / 100)
		// "Red-ish" = red channel dominating both green and blue.
		if c.R > c.G+0.1 && c.R > c.B+0.1 {
			t.Fatalf("ramp colour at %d%% is reddish: %+v", i, c)
		}
	}
}

func TestTextContrast(t *testing.T) {
	if !(rgb{0.98, 0.88, 0.20}).prefersDarkText() {
		t.Error("yellow should get dark text")
	}
	if (rgb{0.17, 0.25, 0.62}).prefersDarkText() {
		t.Error("deep blue should get white text")
	}
}

func TestMergeRuns(t *testing.T) {
	got := mergeRuns([]int{1, 1, 2, 2, 2, 1, 0})
	want := []bandRun{{0, 2, 1}, {2, 5, 2}, {5, 6, 1}, {6, 7, 0}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mergeRuns = %v", got)
	}
	if mergeRuns(nil) != nil {
		t.Error("empty")
	}
}

func TestMeshMaxAbsZIncludesExtrapolation(t *testing.T) {
	m := printer.NewMesh(testGeometry)
	for i := range m.Z {
		for j := range m.Z[i] {
			m.Z[i][j] = 0
		}
	}
	m.Z[0][0] = -0.2 // extrapolating to bed corner (0,0) goes beyond -0.2
	got := meshMaxAbsZ(m, printer.Extents{MinX: 0, MaxX: 200, MinY: 0, MaxY: 210})
	want := math.Abs(m.ZCorrection(0, 0))
	if want <= 0.2 || math.Abs(got-want) > 1e-12 {
		t.Errorf("max = %v, want %v", got, want)
	}
}

func TestFormatZ(t *testing.T) {
	for in, want := range map[float64]string{-0.001: "0.00", 0.125: "0.12", -0.126: "-0.13", math.NaN(): "NAN"} {
		if got := formatZ(in); got != want && !(math.IsNaN(in) && got == "NAN") {
			t.Errorf("formatZ(%v) = %q, want %q", in, got, want)
		}
	}
	if formatEdge(0.025, 0.025) != "+0.025" || formatEdge(-0.1, 0.05) != "-0.10" || formatEdge(0, 0.05) != "0.00" {
		t.Error("formatEdge")
	}
}

var testGeometry = printer.Geometry{MinX: 20, MaxX: 195, MinY: 20, MaxY: 200, NX: 5, NY: 5}

func TestPlotHit(t *testing.T) {
	mp := &meshPlot{pts: []plotPoint{{0, 0, 100, 100}, {1, 0, 115, 100}}}
	if h := mp.hit(103, 104); h != idx(0, 0) { // 5 px away
		t.Errorf("near first: %v", h)
	}
	if h := mp.hit(109, 100); h != idx(1, 0) { // nearest wins
		t.Errorf("nearest: %v", h)
	}
	if h := mp.hit(100, 111); h.OK { // 11 px away
		t.Errorf("outside radius: %v", h)
	}
	if fmtMM(63.75) != "63.75" || fmtMM(20) != "20" || fmtMM(200.0/3) != "66.67" {
		t.Error("fmtMM")
	}
}

func TestPlaceholderText(t *testing.T) {
	if placeholderText(false, false) != "Connect / Show Mesh to load the mesh grid." {
		t.Error("disconnected placeholder")
	}
	if !strings.Contains(placeholderText(true, true), "unavailable") {
		t.Error("unavailable placeholder")
	}
	if placeholderText(true, false) != "Show Mesh to load the mesh grid." {
		t.Error("connected placeholder")
	}
}
