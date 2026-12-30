package main

import (
	"fmt"
	"math"
	"time"

	"github.com/andlabs/ui"
)

// tempHistory is how much history a temperature plot shows (and keeps).
const tempHistory = 5 * time.Minute

type tempSample struct {
	t       time.Time
	current float64
	target  float64 // NaN when unknown
	power   float64 // heater PWM, 0..maxHeaterPower; NaN when unknown
}

// maxHeaterPower is the full-scale heater PWM value Marlin reports in "@:".
const maxHeaterPower = 127

// tempPlot draws one heater's temperature over time, with its setpoint as a
// red horizontal line and its power as a green line on a fixed 0..127 axis
// at the right. Its fields are only touched on the UI thread.
type tempPlot struct {
	title   string
	samples []tempSample
	now     func() time.Time
}

func newTempPlot(title string) *tempPlot {
	return &tempPlot{title: title, now: time.Now}
}

// Add records a sample and drops those older than tempHistory.
func (p *tempPlot) Add(s tempSample) {
	p.samples = append(p.samples, s)
	cut := s.t.Add(-tempHistory)
	i := 0
	for i < len(p.samples) && p.samples[i].t.Before(cut) {
		i++
	}
	// Keep one sample before the window so the line reaches the left edge.
	if i > 0 {
		i--
	}
	p.samples = p.samples[i:]
}

func (p *tempPlot) Clear() { p.samples = nil }

// tempRange returns the plotted temperature range and its gridline step for
// the given samples: it always includes the data and setpoints, at least
// 0..50 °C, padded and rounded out to whole steps.
func tempRange(samples []tempSample) (lo, hi, step float64) {
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, s := range samples {
		lo, hi = math.Min(lo, s.current), math.Max(hi, s.current)
		if !math.IsNaN(s.target) && s.target > 0 {
			lo, hi = math.Min(lo, s.target), math.Max(hi, s.target)
		}
	}
	if math.IsInf(lo, 0) {
		lo, hi = 0, 50
	}
	lo = math.Min(lo, 0)
	hi = math.Max(hi, 50)
	span := hi - lo
	step = 10
	for _, s := range []float64{10, 20, 25, 50, 100} {
		step = s
		if span/s <= 8 {
			break
		}
	}
	lo = math.Floor(lo/step) * step
	hi = math.Ceil((hi+step*0.25)/step) * step
	return lo, hi, step
}

const (
	tpMarginL = 44.0
	tpMarginR = 36.0
	tpMarginT = 22.0
	tpMarginB = 24.0
)

var (
	colTempLine = rgb{0.0, 0.30, 0.85}
	colSetpoint = rgb{0.85, 0.0, 0.0}
	colPower    = rgb{0.0, 0.60, 0.15}
	colGrid     = rgb{0.85, 0.85, 0.85}
)

// tempPlots draws several tempPlots stacked vertically in one Area. (libui
// on macOS lays out two stretchy Areas badly next to the tab's grid.)
type tempPlots []*tempPlot

func (ps tempPlots) Draw(a *ui.Area, dp *ui.AreaDrawParams) {
	fillRect(dp.Context, 0, 0, dp.AreaWidth, dp.AreaHeight, solid(rgb{1, 1, 1}, 1))
	h := dp.AreaHeight / float64(len(ps))
	for i, p := range ps {
		p.draw(dp.Context, float64(i)*h, dp.AreaWidth, h)
	}
}

func (ps tempPlots) MouseEvent(a *ui.Area, me *ui.AreaMouseEvent)  {}
func (ps tempPlots) MouseCrossed(a *ui.Area, left bool)            {}
func (ps tempPlots) DragBroken(a *ui.Area)                         {}
func (ps tempPlots) KeyEvent(a *ui.Area, ke *ui.AreaKeyEvent) bool { return false }

// draw draws the plot in the full-width band starting at top.
func (p *tempPlot) draw(ctx *ui.DrawContext, top, areaW, areaH float64) {
	x0, y0 := tpMarginL, top+tpMarginT
	w := areaW - tpMarginL - tpMarginR
	h := areaH - tpMarginT - tpMarginB
	if w <= 10 || h <= 10 {
		return
	}

	// Title: each value is coloured like its line.
	title := p.title
	var runs []textRun
	add := func(sep, val string, c rgb) {
		title += sep
		runs = append(runs, textRun{start: len(title), end: len(title) + len(val), colour: c})
		title += val
	}
	var last *tempSample
	if n := len(p.samples); n > 0 {
		last = &p.samples[n-1]
		add("   ", fmt.Sprintf("%.1f °C", last.current), colTempLine)
		if !math.IsNaN(last.target) {
			add(" / ", fmt.Sprintf("%.0f °C", last.target), colSetpoint)
		}
		if !math.IsNaN(last.power) {
			add("   ", fmt.Sprintf("power %.0f", last.power), colPower)
		}
	}
	drawText(ctx, title, x0, top+3, textStyle{colour: colAxis, bold: true, runs: runs})

	fillRect(ctx, x0, y0, w, h, solid(colBg, 1))

	lo, hi, step := tempRange(p.samples)
	yOf := func(v float64) float64 { return y0 + h - (v-lo)/(hi-lo)*h }
	thin := &ui.DrawStrokeParams{Cap: ui.DrawLineCapFlat, Join: ui.DrawLineJoinMiter, Thickness: 1, MiterLimit: ui.DrawDefaultMiterLimit}

	// Horizontal gridlines and temperature labels.
	for v := lo; v <= hi+1e-9; v += step {
		y := yOf(v)
		line(ctx, x0, y, x0+w, y, solid(colGrid, 1), thin)
		lbl := fmt.Sprintf("%.0f", v)
		drawText(ctx, lbl, x0-6-textWidthEm(lbl)*plotFontSize, y-plotFontSize*0.65, textStyle{colour: colAxis})
	}

	// Time axis: the last tempHistory, one gridline per minute.
	now := p.now()
	start := now.Add(-tempHistory)
	xOf := func(t time.Time) float64 {
		return x0 + float64(t.Sub(start))/float64(tempHistory)*w
	}
	for m := 0; m <= int(tempHistory/time.Minute); m++ {
		x := x0 + float64(m)*w/float64(tempHistory/time.Minute)
		line(ctx, x, y0, x, y0+h, solid(colGrid, 1), thin)
		lbl := "now"
		if back := int(tempHistory/time.Minute) - m; back > 0 {
			lbl = fmt.Sprintf("-%dm", back)
		}
		drawCentered(ctx, lbl, x, y0+h+4, textStyle{colour: colAxis})
	}

	strokeRect(ctx, x0, y0, w, h, solid(colAxis, 1), thin)

	// Power axis on the right: fixed 0..maxHeaterPower, labels only.
	pOf := func(v float64) float64 { return y0 + h - v/maxHeaterPower*h }
	for _, v := range []float64{0, maxHeaterPower} {
		drawText(ctx, fmt.Sprintf("%.0f", v), x0+w+6, pOf(v)-plotFontSize*0.65, textStyle{colour: colPower})
	}

	if len(p.samples) == 0 {
		drawCentered(ctx, "No data — start monitoring", x0+w/2, y0+h/2-plotFontSize, textStyle{colour: colAxis, italic: true, boxWidth: 300})
		return
	}

	clip := ui.DrawNewPath(ui.DrawFillModeWinding)
	clip.AddRectangle(x0, y0, w, h)
	clip.End()
	ctx.Save()
	ctx.Clip(clip)
	clip.Free()

	// Setpoint: a red step line, horizontal while the target is unchanged.
	if last != nil && !math.IsNaN(last.target) {
		sp := ui.DrawNewPath(ui.DrawFillModeWinding)
		started := false
		for i, s := range p.samples {
			if math.IsNaN(s.target) {
				started = false
				continue
			}
			x, y := xOf(s.t), yOf(s.target)
			if !started {
				sp.NewFigure(x, y)
				started = true
			} else {
				sp.LineTo(x, yOf(p.samples[i-1].target))
				sp.LineTo(x, y)
			}
		}
		if started {
			sp.LineTo(x0+w, yOf(last.target))
		}
		sp.End()
		ctx.Stroke(sp, solid(colSetpoint, 1), &ui.DrawStrokeParams{Cap: ui.DrawLineCapFlat, Join: ui.DrawLineJoinMiter, Thickness: 1.5, MiterLimit: ui.DrawDefaultMiterLimit})
		sp.Free()
	}

	// Heater power: a green step line (PWM holds until the next report).
	pw := ui.DrawNewPath(ui.DrawFillModeWinding)
	started := false
	for i, s := range p.samples {
		if math.IsNaN(s.power) {
			started = false
			continue
		}
		x, y := xOf(s.t), pOf(math.Max(0, math.Min(s.power, maxHeaterPower)))
		if !started {
			pw.NewFigure(x, y)
			started = true
		} else {
			pw.LineTo(x, pOf(math.Max(0, math.Min(p.samples[i-1].power, maxHeaterPower))))
			pw.LineTo(x, y)
		}
	}
	if started && !math.IsNaN(last.power) {
		pw.LineTo(xOf(last.t)+1, pOf(math.Max(0, math.Min(last.power, maxHeaterPower))))
	}
	pw.End()
	ctx.Stroke(pw, solid(colPower, 1), &ui.DrawStrokeParams{Cap: ui.DrawLineCapFlat, Join: ui.DrawLineJoinMiter, Thickness: 1.5, MiterLimit: ui.DrawDefaultMiterLimit})
	pw.Free()

	// Measured temperature.
	tp := ui.DrawNewPath(ui.DrawFillModeWinding)
	for i, s := range p.samples {
		if i == 0 {
			tp.NewFigure(xOf(s.t), yOf(s.current))
		} else {
			tp.LineTo(xOf(s.t), yOf(s.current))
		}
	}
	if len(p.samples) == 1 {
		tp.LineTo(xOf(p.samples[0].t)+1, yOf(p.samples[0].current))
	}
	tp.End()
	ctx.Stroke(tp, solid(colTempLine, 1), &ui.DrawStrokeParams{Cap: ui.DrawLineCapRound, Join: ui.DrawLineJoinRound, Thickness: 2, MiterLimit: ui.DrawDefaultMiterLimit})
	tp.Free()

	ctx.Restore()
}

func line(ctx *ui.DrawContext, x1, y1, x2, y2 float64, b *ui.DrawBrush, sp *ui.DrawStrokeParams) {
	p := ui.DrawNewPath(ui.DrawFillModeWinding)
	p.NewFigure(x1, y1)
	p.LineTo(x2, y2)
	p.End()
	ctx.Stroke(p, b, sp)
	p.Free()
}
