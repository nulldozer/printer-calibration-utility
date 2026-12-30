package main

import (
	"math"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

// Height banding for the mesh heatmap. Bands are symmetric around 0: band k
// covers [k*Step, (k+1)*Step) for k in [-K, K-1], so 0 is always a band edge.

// bandSteps are the candidate band widths (mm), smallest first.
var bandSteps = []float64{0.01, 0.02, 0.025, 0.05, 0.1, 0.2, 0.25, 0.5, 1, 2, 5}

// maxBandsPerSide limits the legend to at most 2*maxBandsPerSide entries.
const maxBandsPerSide = 5

type bandScale struct {
	Step float64
	K    int // bands per side; total bands = 2K
}

// newBandScale picks the smallest step for which maxAbs fits within
// maxBandsPerSide bands on each side of zero.
func newBandScale(maxAbs float64) bandScale {
	if math.IsNaN(maxAbs) || maxAbs < 0 {
		maxAbs = 0
	}
	for _, s := range bandSteps {
		k := int(math.Ceil(maxAbs/s - 1e-9))
		if k <= maxBandsPerSide {
			if k < 1 {
				k = 1
			}
			return bandScale{Step: s, K: k}
		}
	}
	s := bandSteps[len(bandSteps)-1]
	return bandScale{Step: s, K: maxBandsPerSide}
}

// NumBands is the total number of bands.
func (b bandScale) NumBands() int { return 2 * b.K }

// Band returns the band index in [0, NumBands) for z (0 = lowest band).
// Values beyond the range are clamped into the outermost band.
func (b bandScale) Band(z float64) int {
	k := int(math.Floor(z/b.Step + 1e-9))
	if k < -b.K {
		k = -b.K
	}
	if k > b.K-1 {
		k = b.K - 1
	}
	return k + b.K
}

// Bounds returns the [lo, hi) height range of band idx.
func (b bandScale) Bounds(idx int) (lo, hi float64) {
	k := idx - b.K
	return float64(k) * b.Step, float64(k+1) * b.Step
}

type rgb struct{ R, G, B float64 }

// Colour ramp: blue -> teal -> green -> yellow. Deliberately contains no
// red, which is reserved for the guessed-point markers.
var bandRamp = []rgb{
	{0.17, 0.25, 0.62}, // deep blue
	{0.20, 0.47, 0.80}, // blue
	{0.13, 0.62, 0.62}, // teal
	{0.30, 0.72, 0.38}, // green
	{0.98, 0.88, 0.20}, // yellow
}

// rampColour samples bandRamp at t in [0, 1].
func rampColour(t float64) rgb {
	if t <= 0 {
		return bandRamp[0]
	}
	if t >= 1 {
		return bandRamp[len(bandRamp)-1]
	}
	f := t * float64(len(bandRamp)-1)
	i := int(f)
	u := f - float64(i)
	a, c := bandRamp[i], bandRamp[i+1]
	return rgb{a.R + (c.R-a.R)*u, a.G + (c.G-a.G)*u, a.B + (c.B-a.B)*u}
}

// Colour returns the fill colour of band idx. Since the bands are symmetric,
// 0 mm always sits at the ramp's midpoint (between teal and green).
func (b bandScale) Colour(idx int) rgb {
	n := b.NumBands()
	if n <= 1 {
		return rampColour(0.5)
	}
	return rampColour((float64(idx) + 0.5) / float64(n))
}

// luminance is the relative luminance used to choose black or white text.
func (c rgb) luminance() float64 {
	lin := func(v float64) float64 {
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// prefersDarkText reports whether black text contrasts better than white on c.
func (c rgb) prefersDarkText() bool {
	l := c.luminance()
	return (l+0.05)/0.05 >= 1.05/(l+0.05)
}

// meshMaxAbsZ returns the largest |Z| of the interpolated surface over the
// plotted area. A clamped bilinear surface takes its extremes at the corners
// of its pieces, so evaluating at every mesh line and area edge is exact.
func meshMaxAbsZ(m *printer.Mesh, ext printer.Extents) float64 {
	xs := []float64{ext.MinX, ext.MaxX}
	for i := 0; i < m.NX; i++ {
		xs = append(xs, m.PointX(i))
	}
	ys := []float64{ext.MinY, ext.MaxY}
	for j := 0; j < m.NY; j++ {
		ys = append(ys, m.PointY(j))
	}
	maxAbs := 0.0
	for _, x := range xs {
		for _, y := range ys {
			if v := math.Abs(m.ZCorrection(x, y)); v > maxAbs {
				maxAbs = v
			}
		}
	}
	return maxAbs
}

// bandRun is a horizontal run of equal-band sample cells, [Start, End).
type bandRun struct {
	Start, End, Band int
}

// mergeRuns collapses consecutive equal band indexes into runs.
func mergeRuns(bands []int) []bandRun {
	var runs []bandRun
	for i, b := range bands {
		if len(runs) > 0 && runs[len(runs)-1].Band == b {
			runs[len(runs)-1].End = i + 1
			continue
		}
		runs = append(runs, bandRun{Start: i, End: i + 1, Band: b})
	}
	return runs
}
