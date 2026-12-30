package main

import (
	"fmt"
	"math"
	"runtime"
	"strings"

	"github.com/andlabs/ui"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

// meshPlot draws the bed heatmap. Its fields are only touched on the UI
// thread.
type meshPlot struct {
	mesh    *printer.Mesh // always Bounded when non-nil
	guessed *printer.GuessedPoints
	extents printer.Extents // plotted bed area (see printer.PlotExtents)
	empty   string          // message shown when mesh is nil

	// Interaction (see MouseEvent). pts holds the screen position of every
	// mesh point from the last Draw.
	pts      []plotPoint
	hover    meshIdx
	sel      meshIdx
	nozzle   meshIdx // mesh point the nozzle was moved to, if still there
	onSelect func(i, j int)
}

// meshIdx is an optional mesh point index.
type meshIdx struct {
	I, J int
	OK   bool
}

func idx(i, j int) meshIdx { return meshIdx{i, j, true} }

type plotPoint struct {
	i, j int
	x, y float64
}

// hitRadius is how close (px) the pointer must be to a mesh point to
// highlight and select it.
const hitRadius = 10.0

// hit returns the mesh point within hitRadius of (x, y), the nearest if
// several are.
func (mp *meshPlot) hit(x, y float64) meshIdx {
	best, bestD := meshIdx{}, hitRadius*hitRadius
	for _, p := range mp.pts {
		if d := (p.x-x)*(p.x-x) + (p.y-y)*(p.y-y); d <= bestD {
			best, bestD = idx(p.i, p.j), d
		}
	}
	return best
}

const (
	plotCellPx  = 3.0 // sample cell size in pixels
	plotMarginL = 40.0
	plotMarginR = 16.0
	plotMarginT = 24.0
	plotMarginB = 40.0
	// Legend (its own Area under the plot, one item per row).
	legendSwatch  = 14.0
	legendRowH    = 20.0
	legendPad     = 8.0
	legendItemW   = 320.0
	plotFontSize  = 11.0
	plotLabelBoxW = 80.0
)

var (
	colGuessed  = rgb{0.80, 0.0, 0.0}
	colAxis     = rgb{0.25, 0.25, 0.25}
	colBg       = rgb{0.96, 0.96, 0.96}
	colBoundary = rgb{0.10, 0.10, 0.10}
	colEdited   = rgb{0.0, 0.30, 0.85}
	colSelect   = rgb{0.0, 0.0, 0.0}
)

func solid(c rgb, a float64) *ui.DrawBrush {
	return &ui.DrawBrush{Type: ui.DrawBrushTypeSolid, R: c.R, G: c.G, B: c.B, A: a}
}

func plotFontFamily() ui.TextFamily {
	switch runtime.GOOS {
	case "windows":
		return "Segoe UI"
	case "darwin":
		return "Helvetica"
	default:
		return "Sans"
	}
}

type textStyle struct {
	colour   rgb
	bg       *ui.TextBackground
	bold     bool
	italic   bool
	size     float64
	align    ui.DrawTextAlign
	boxWidth float64
	runs     []textRun // recolour parts of the text
}

// textRun colours the bytes [start, end) of a drawText string.
type textRun struct {
	start, end int
	colour     rgb
}

// drawText draws s with its layout box's top-left at (x, y).
func drawText(ctx *ui.DrawContext, s string, x, y float64, st textStyle) {
	if st.size == 0 {
		st.size = plotFontSize
	}
	if st.boxWidth == 0 {
		st.boxWidth = 400
	}
	as := ui.NewAttributedString(s)
	defer as.Free()
	n := len(s)
	as.SetAttribute(ui.TextColor{R: st.colour.R, G: st.colour.G, B: st.colour.B, A: 1}, 0, n)
	for _, r := range st.runs {
		as.SetAttribute(ui.TextColor{R: r.colour.R, G: r.colour.G, B: r.colour.B, A: 1}, r.start, r.end)
	}
	if st.bg != nil {
		as.SetAttribute(*st.bg, 0, n)
	}
	font := &ui.FontDescriptor{
		Family:  plotFontFamily(),
		Size:    ui.TextSize(st.size),
		Weight:  ui.TextWeightNormal,
		Italic:  ui.TextItalicNormal,
		Stretch: ui.TextStretchNormal,
	}
	if st.bold {
		font.Weight = ui.TextWeightBold
	}
	if st.italic {
		font.Italic = ui.TextItalicItalic
	}
	tl := ui.DrawNewTextLayout(&ui.DrawTextLayoutParams{
		String:      as,
		DefaultFont: font,
		Width:       st.boxWidth,
		Align:       st.align,
	})
	defer tl.Free()
	ctx.Text(tl, x, y)
}

// drawCentered draws s horizontally centred on cx. libui on macOS ignores
// DrawTextAlignCenter for these layouts and the Go binding has no text
// extents, so a single-line label is centred using an estimate of its width
// (Helvetica advance widths, exact for the numeric labels used here).
func drawCentered(ctx *ui.DrawContext, s string, cx, y float64, st textStyle) {
	if st.boxWidth == 0 {
		st.boxWidth = plotLabelBoxW
	}
	if strings.Contains(s, "\n") {
		st.align = ui.DrawTextAlignCenter
		drawText(ctx, s, cx-st.boxWidth/2, y, st)
		return
	}
	size := st.size
	if size == 0 {
		size = plotFontSize
	}
	w := textWidthEm(s) * size
	st.align = ui.DrawTextAlignLeft
	st.boxWidth = w + size // slack so the estimate never wraps
	drawText(ctx, s, cx-w/2, y, st)
}

// textWidthEm estimates the width of s in Helvetica, in ems.
func textWidthEm(s string) float64 {
	w := 0.0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r == '?', r == '+':
			w += 0.556
		case r == '-', r == '(', r == ')':
			w += 0.333
		case r == '.', r == ',', r == ' ', r == ':':
			w += 0.278
		case r >= 'A' && r <= 'Z':
			w += 0.667
		default:
			w += 0.52
		}
	}
	return w
}

func fillRect(ctx *ui.DrawContext, x, y, w, h float64, b *ui.DrawBrush) {
	p := ui.DrawNewPath(ui.DrawFillModeWinding)
	p.AddRectangle(x, y, w, h)
	p.End()
	ctx.Fill(p, b)
	p.Free()
}

func strokeRect(ctx *ui.DrawContext, x, y, w, h float64, b *ui.DrawBrush, sp *ui.DrawStrokeParams) {
	p := ui.DrawNewPath(ui.DrawFillModeWinding)
	p.AddRectangle(x, y, w, h)
	p.End()
	ctx.Stroke(p, b, sp)
	p.Free()
}

func circlePath(cx, cy, r float64) *ui.DrawPath {
	p := ui.DrawNewPath(ui.DrawFillModeWinding)
	p.NewFigureWithArc(cx, cy, r, 0, 2*math.Pi, false)
	p.CloseFigure()
	p.End()
	return p
}

// formatZ formats a mesh value with 2 decimals, avoiding "-0.00".
func formatZ(z float64) string {
	if math.IsNaN(z) {
		return "NAN"
	}
	s := fmt.Sprintf("%.2f", z)
	if s == "-0.00" {
		s = "0.00"
	}
	return s
}

func formatEdge(v, step float64) string {
	dec := 2
	if step < 0.05 && math.Abs(step*100-math.Round(step*100)) > 1e-9 {
		dec = 3
	}
	if math.Abs(v) < 1e-12 {
		v = 0
	}
	if v > 0 {
		return fmt.Sprintf("+%.*f", dec, v)
	}
	return fmt.Sprintf("%.*f", dec, v)
}

func (mp *meshPlot) Draw(a *ui.Area, dp *ui.AreaDrawParams) {
	ctx := dp.Context
	fillRect(ctx, 0, 0, dp.AreaWidth, dp.AreaHeight, solid(colBg, 1))

	m := mp.mesh
	mp.pts = mp.pts[:0]
	if m == nil {
		msg := mp.empty
		if msg == "" {
			msg = "No mesh loaded.\nClick \"Show Mesh\" to read the stored mesh from the printer,\nor run the bed leveling routine."
		}
		w := math.Min(dp.AreaWidth-20, 460)
		drawText(ctx, msg, (dp.AreaWidth-w)/2, dp.AreaHeight/2-30, textStyle{
			colour: colAxis, size: 13, align: ui.DrawTextAlignCenter, boxWidth: w,
		})
		return
	}

	ext := mp.plotExtents()
	bedW, bedH := ext.MaxX-ext.MinX, ext.MaxY-ext.MinY
	scale := newBandScale(meshMaxAbsZ(m, ext))
	guessedOK := mp.guessed.GuessedKnown(m)
	editedAny := mp.guessed.Matches(m) && len(mp.guessed.Edited) > 0

	availW := dp.AreaWidth - plotMarginL - plotMarginR
	availH := dp.AreaHeight - plotMarginT - plotMarginB
	s := math.Min(availW/bedW, availH/bedH)
	if s <= 0 {
		return
	}
	pw, ph := bedW*s, bedH*s
	ox := plotMarginL
	oy := plotMarginT + (availH-ph)/2
	// Bed -> screen. Y increases upwards (front of the bed at the bottom).
	sx := func(x float64) float64 { return ox + (x-ext.MinX)*s }
	sy := func(y float64) float64 { return oy + (ext.MaxY-y)*s }

	// Heatmap: sample at cell centres, merge equal-band runs per row and
	// accumulate one path per band.
	ncols := int(math.Ceil(pw / plotCellPx))
	nrows := int(math.Ceil(ph / plotCellPx))
	cw, ch := pw/float64(ncols), ph/float64(nrows)
	paths := make([]*ui.DrawPath, scale.NumBands())
	bands := make([]int, ncols)
	for r := 0; r < nrows; r++ {
		y0 := oy + float64(r)*ch
		by := ext.MaxY - (float64(r)+0.5)*ch/s
		for c := 0; c < ncols; c++ {
			bx := ext.MinX + (float64(c)+0.5)*cw/s
			bands[c] = scale.Band(m.ZCorrection(bx, by))
		}
		// Slight overlap hides anti-aliasing seams between rows.
		hgt := ch
		if r < nrows-1 {
			hgt += 0.5
		}
		for _, run := range mergeRuns(bands) {
			p := paths[run.Band]
			if p == nil {
				p = ui.DrawNewPath(ui.DrawFillModeWinding)
				paths[run.Band] = p
			}
			w := float64(run.End-run.Start) * cw
			if run.End < ncols {
				w += 0.5
			}
			p.AddRectangle(ox+float64(run.Start)*cw, y0, w, hgt)
		}
	}
	for i, p := range paths {
		if p == nil {
			continue
		}
		p.End()
		ctx.Fill(p, solid(scale.Colour(i), 1))
		p.Free()
	}

	// Wash out the extrapolated area outside the mesh bounds.
	mx0, mx1 := sx(m.MinX), sx(m.MaxX)
	my0, my1 := sy(m.MaxY), sy(m.MinY) // screen top, bottom
	wash := ui.DrawNewPath(ui.DrawFillModeAlternate)
	wash.AddRectangle(ox, oy, pw, ph)
	wash.AddRectangle(mx0, my0, mx1-mx0, my1-my0)
	wash.End()
	ctx.Fill(wash, solid(rgb{1, 1, 1}, 0.45))
	wash.Free()

	// Bed outline and mesh-bounds outline.
	strokeRect(ctx, ox, oy, pw, ph, solid(colAxis, 1), &ui.DrawStrokeParams{Thickness: 1, MiterLimit: 10})
	strokeRect(ctx, mx0, my0, mx1-mx0, my1-my0, solid(colBoundary, 0.85), &ui.DrawStrokeParams{
		Thickness: 1.5, MiterLimit: 10, Dashes: []float64{6, 4},
	})

	// Axes ticks (mm).
	tick := &ui.DrawStrokeParams{Thickness: 1, MiterLimit: 10}
	for x := math.Ceil(ext.MinX/50) * 50; x <= ext.MaxX+1e-9; x += 50 {
		p := ui.DrawNewPath(ui.DrawFillModeWinding)
		p.NewFigure(sx(x), oy+ph)
		p.LineTo(sx(x), oy+ph+4)
		p.End()
		ctx.Stroke(p, solid(colAxis, 1), tick)
		p.Free()
		drawCentered(ctx, fmt.Sprintf("%.0f", x), sx(x), oy+ph+5, textStyle{colour: colAxis, size: 10, boxWidth: 40})
	}
	for y := math.Ceil(ext.MinY/50) * 50; y <= ext.MaxY+1e-9; y += 50 {
		p := ui.DrawNewPath(ui.DrawFillModeWinding)
		p.NewFigure(ox-4, sy(y))
		p.LineTo(ox, sy(y))
		p.End()
		ctx.Stroke(p, solid(colAxis, 1), tick)
		p.Free()
		drawText(ctx, fmt.Sprintf("%.0f", y), ox-38, sy(y)-7, textStyle{
			colour: colAxis, size: 10, align: ui.DrawTextAlignRight, boxWidth: 32,
		})
	}
	back := "Back"
	if ext.Approximate {
		back = "Back  (bed size estimated from mesh)"
	}
	drawCentered(ctx, back, ox+pw/2, oy-17, textStyle{colour: colAxis, size: 10, boxWidth: 260})
	drawCentered(ctx, "Front  (X mm →)", ox+pw/2, oy+ph+20, textStyle{colour: colAxis, size: 10, boxWidth: 160})

	// Mesh points.
	lineH := plotFontSize * 1.3
	for i := 0; i < m.NX; i++ {
		for j := 0; j < m.NY; j++ {
			px, py := sx(m.PointX(i)), sy(m.PointY(j))
			mp.pts = append(mp.pts, plotPoint{i, j, px, py})
			z := m.Z[i][j]
			if editedAny && mp.guessed.IsEdited(i, j) {
				// Blue filled dot (white halo), blue bold label.
				dot := circlePath(px, py, 3.5)
				ctx.Stroke(dot, solid(rgb{1, 1, 1}, 0.9), &ui.DrawStrokeParams{Thickness: 2, MiterLimit: 10})
				ctx.Fill(dot, solid(colEdited, 1))
				dot.Free()
				drawCentered(ctx, formatZ(z), px, py-8-lineH, textStyle{
					colour: colEdited, bold: true,
					bg: &ui.TextBackground{R: 1, G: 1, B: 1, A: 0.85},
				})
				continue
			}
			if guessedOK && mp.guessed.Contains(i, j) {
				// Hollow red ring (white halo for contrast), red bold italic
				// label with a "?" suffix.
				ring := circlePath(px, py, 5)
				ctx.Stroke(ring, solid(rgb{1, 1, 1}, 0.9), &ui.DrawStrokeParams{Thickness: 4, MiterLimit: 10})
				ctx.Stroke(ring, solid(colGuessed, 1), &ui.DrawStrokeParams{Thickness: 2, MiterLimit: 10})
				ring.Free()
				drawCentered(ctx, formatZ(z)+"?", px, py-8-lineH, textStyle{
					colour: colGuessed, bold: true, italic: true,
					bg: &ui.TextBackground{R: 1, G: 1, B: 1, A: 0.85},
				})
				continue
			}
			under := scale.Colour(scale.Band(m.ZCorrection(m.PointX(i), m.PointY(j))))
			fg, bgc := rgb{0, 0, 0}, rgb{1, 1, 1}
			if !under.prefersDarkText() {
				fg, bgc = bgc, fg
			}
			dot := circlePath(px, py, 2.5)
			ctx.Fill(dot, solid(fg, 1))
			dot.Free()
			drawCentered(ctx, formatZ(z), px, py-6-lineH, textStyle{
				colour: fg,
				bg:     &ui.TextBackground{R: bgc.R, G: bgc.G, B: bgc.B, A: 0.5},
			})
		}
	}

	mp.drawMarkers(ctx, sx, sy)

}

// legendItem is one entry of the plot legend: a marker and a label.
type legendItem struct {
	w      float64 // total width, including the trailing gap
	marker func(ctx *ui.DrawContext, x, y float64)
	label  string
	style  textStyle
	x, y   float64 // filled in by layoutLegend (relative to the legend origin)
}

// drawMarkers draws the hover highlight, the selection ring and the nozzle
// marker over the mesh points.
func (mp *meshPlot) drawMarkers(ctx *ui.DrawContext, sx, sy func(float64) float64) {
	m := mp.mesh
	at := func(p meshIdx) (float64, float64, bool) {
		if !p.OK || p.I >= m.NX || p.J >= m.NY {
			return 0, 0, false
		}
		return sx(m.PointX(p.I)), sy(m.PointY(p.J)), true
	}
	if x, y, ok := at(mp.hover); ok {
		c := circlePath(x, y, hitRadius)
		ctx.Fill(c, solid(rgb{1, 1, 1}, 0.35))
		ctx.Stroke(c, solid(colSelect, 0.6), &ui.DrawStrokeParams{Thickness: 1, MiterLimit: 10})
		c.Free()
	}
	if x, y, ok := at(mp.sel); ok {
		c := circlePath(x, y, hitRadius-1)
		ctx.Stroke(c, solid(rgb{1, 1, 1}, 0.95), &ui.DrawStrokeParams{Thickness: 5, MiterLimit: 10})
		ctx.Stroke(c, solid(colSelect, 1), &ui.DrawStrokeParams{Thickness: 2.5, MiterLimit: 10})
		c.Free()
	}
	if x, y, ok := at(mp.nozzle); ok {
		drawNozzle(ctx, x, y)
	}
}

// drawNozzle draws a small downward triangle (the nozzle) just above (x, y).
func drawNozzle(ctx *ui.DrawContext, x, y float64) {
	p := ui.DrawNewPath(ui.DrawFillModeWinding)
	p.NewFigure(x, y-hitRadius-1)
	p.LineTo(x-6, y-hitRadius-11)
	p.LineTo(x+6, y-hitRadius-11)
	p.CloseFigure()
	p.End()
	ctx.Stroke(p, solid(rgb{1, 1, 1}, 0.95), &ui.DrawStrokeParams{Thickness: 3, MiterLimit: 10})
	ctx.Fill(p, solid(rgb{0.9, 0.45, 0}, 1))
	p.Free()
}

func buildLegend(scale bandScale, guessedOK, editedAny bool) []*legendItem {
	sw := legendSwatch
	small := textStyle{colour: colAxis, size: 10}
	items := []*legendItem{{
		w: 60, label: "Z (mm)", style: textStyle{colour: colAxis, bold: true},
	}}
	for idx := scale.NumBands() - 1; idx >= 0; idx-- {
		lo, hi := scale.Bounds(idx)
		label := formatEdge(lo, scale.Step) + " … " + formatEdge(hi, scale.Step)
		if idx == scale.NumBands()-1 {
			label = "≥ " + formatEdge(lo, scale.Step)
		} else if idx == 0 {
			label = "< " + formatEdge(hi, scale.Step)
		}
		c := scale.Colour(idx)
		items = append(items, &legendItem{
			w: 118, label: label, style: small,
			marker: func(ctx *ui.DrawContext, x, y float64) {
				fillRect(ctx, x, y, sw, sw, solid(c, 1))
				strokeRect(ctx, x, y, sw, sw, solid(colAxis, 0.6), &ui.DrawStrokeParams{Thickness: 0.5, MiterLimit: 10})
			},
		})
	}
	items = append(items, &legendItem{
		label: "probed (G29 P1)", style: small,
		marker: func(ctx *ui.DrawContext, x, y float64) {
			dot := circlePath(x+sw/2, y+7, 2.5)
			ctx.Fill(dot, solid(rgb{0, 0, 0}, 1))
			dot.Free()
		},
	})
	guessLabel := "guessed by G29 P3 (?)"
	if !guessedOK {
		guessLabel = "guessed points unknown"
	}
	items = append(items, &legendItem{
		w: 175, label: guessLabel, style: textStyle{colour: colGuessed, size: 10, italic: true, bold: true},
		marker: func(ctx *ui.DrawContext, x, y float64) {
			ring := circlePath(x+sw/2, y+7, 5)
			ctx.Stroke(ring, solid(colGuessed, 1), &ui.DrawStrokeParams{Thickness: 2, MiterLimit: 10})
			ring.Free()
		},
	})
	if editedAny {
		items = append(items, &legendItem{
			w: 120, label: "edited by hand", style: textStyle{colour: colEdited, size: 10, bold: true},
			marker: func(ctx *ui.DrawContext, x, y float64) {
				dot := circlePath(x+sw/2, y+7, 3.5)
				ctx.Fill(dot, solid(colEdited, 1))
				dot.Free()
			},
		})
	}
	items = append(items, &legendItem{
		w: 80, label: "nozzle", style: small,
		marker: func(ctx *ui.DrawContext, x, y float64) { drawNozzle(ctx, x+sw/2, y+hitRadius+13) },
	})
	items = append(items, &legendItem{
		w: 260, label: "mesh bounds\n(lighter outside =\nextrapolated)", style: small,
		marker: func(ctx *ui.DrawContext, x, y float64) {
			strokeRect(ctx, x, y, sw, sw, solid(colBoundary, 0.85), &ui.DrawStrokeParams{Thickness: 1.5, MiterLimit: 10, Dashes: []float64{3, 2}})
		},
	})
	return items
}

// layoutLegend stacks the items vertically, one per row, and returns the
// number of rows.
func layoutLegend(items []*legendItem) int {
	for k, it := range items {
		it.x, it.y, it.w = 0, float64(k)*legendRowH, legendItemW
	}
	return len(items)
}

func drawLegend(ctx *ui.DrawContext, items []*legendItem, ox, oy float64) {
	for _, it := range items {
		x, y := ox+it.x, oy+it.y
		tx := x
		if it.marker != nil {
			it.marker(ctx, x, y)
			tx = x + legendSwatch + 6
		}
		st := it.style
		st.boxWidth = it.w - (tx - x) - 4
		drawText(ctx, it.label, tx, y, st)
	}
}

// MouseEvent highlights the mesh point under the pointer and selects it on
// a left click. It runs on the UI thread.
func (mp *meshPlot) MouseEvent(a *ui.Area, me *ui.AreaMouseEvent) {
	h := mp.hit(me.X, me.Y)
	if h != mp.hover {
		mp.hover = h
		a.QueueRedrawAll()
	}
	if me.Down == 1 && h.OK {
		if h != mp.sel {
			mp.sel = h
			a.QueueRedrawAll()
		}
		if mp.onSelect != nil {
			mp.onSelect(h.I, h.J)
		}
	}
}

func (mp *meshPlot) MouseCrossed(a *ui.Area, left bool) {
	if left && mp.hover.OK {
		mp.hover = meshIdx{}
		a.QueueRedrawAll()
	}
}

func (mp *meshPlot) DragBroken(a *ui.Area)                         {}
func (mp *meshPlot) KeyEvent(a *ui.Area, ke *ui.AreaKeyEvent) bool { return false }

// plotExtents returns the plotted bed area, falling back to the mesh bounds.
// mp.mesh must be non-nil.
func (mp *meshPlot) plotExtents() printer.Extents {
	ext := mp.extents
	if ext.MaxX-ext.MinX <= 0 || ext.MaxY-ext.MinY <= 0 {
		ext = printer.PlotExtents(mp.mesh.Geometry, nil)
	}
	return ext
}

// legendItems returns the legend for the current mesh (nil without one).
func (mp *meshPlot) legendItems() []*legendItem {
	m := mp.mesh
	if m == nil {
		return nil
	}
	scale := newBandScale(meshMaxAbsZ(m, mp.plotExtents()))
	return buildLegend(scale, mp.guessed.GuessedKnown(m), mp.guessed.Matches(m) && len(mp.guessed.Edited) > 0)
}

// meshLegend draws the plot's legend in its own Area, as a vertical list.
type meshLegend struct{ plot *meshPlot }

func (l *meshLegend) Draw(a *ui.Area, dp *ui.AreaDrawParams) {
	ctx := dp.Context
	fillRect(ctx, 0, 0, dp.AreaWidth, dp.AreaHeight, solid(colBg, 1))
	items := l.plot.legendItems()
	layoutLegend(items)
	drawLegend(ctx, items, legendPad, legendPad)
}

func (l *meshLegend) MouseEvent(a *ui.Area, me *ui.AreaMouseEvent)  {}
func (l *meshLegend) MouseCrossed(a *ui.Area, left bool)            {}
func (l *meshLegend) DragBroken(a *ui.Area)                         {}
func (l *meshLegend) KeyEvent(a *ui.Area, ke *ui.AreaKeyEvent) bool { return false }
