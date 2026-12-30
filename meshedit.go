package main

import (
	"fmt"
	"math"
	"strconv"
	"sync/atomic"

	"github.com/andlabs/ui"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

// Mesh point editor: the "Selected Point" panel next to the heatmap.
//
// Workflow (paper test): click a point on the heatmap, "Move nozzle here"
// (lift, move, lower to logical Z=editApproachZ with leveling on, i.e.
// that far above where the mesh says the bed is), adjust with -/+ until the paper drags, then
// "Set zero point". That sets the point to the nozzle's physical height
// (fade included), so logical Z=0 now puts the nozzle exactly there, and
// saves the mesh to EEPROM slot 0.
//
// Saving on every set is cheap: G29 S0 rewrites the slot, but Marlin's AVR
// EEPROM driver only writes the bytes that changed and mesh slots have no
// CRC, so only the edited point's 4 bytes wear (rated ~100,000 writes).

var editSteps = []float64{0.01, 0.05, 0.1}

const (
	editMaxOffset = 3.0 // |logical Z| limit for -/+ (mm)
	editApproachZ = 1.0 // "Move nozzle here" stops this far above the mesh (mm)
)

type pointEditor struct {
	client *printer.Client
	view   *meshView

	title, pos, meshVal, nozzle, printerPos, pending, msg *ui.Label
	moveBtn, zeroBtn, setBtn                              *ui.Button
	stepBtns                                              []*ui.Button // −/+ for each of editSteps

	// UI-thread state. The selection and nozzle marker live in view.plot.
	at        meshIdx // point the nozzle was last moved to
	atGen     int64   // client.MotionGen() right after our last move
	z         float64 // logical Z commanded at `at`
	fade      float64
	fadeKnown bool
	reported  *printer.Position
	whyShown  string // message currently explaining why editing is off

	seenGen atomic.Int64 // serial goroutine: last MotionGen it refreshed for
}

func newPointEditor(client *printer.Client, view *meshView) *pointEditor {
	e := &pointEditor{client: client, view: view}
	client.AddBedLevelListener(e.onLine)
	return e
}

func (e *pointEditor) Build() ui.Control {
	box := ui.NewVerticalBox()
	box.SetPadded(true)

	e.title = ui.NewLabel("")
	e.pos = ui.NewLabel("")
	e.meshVal = ui.NewLabel("")
	box.Append(e.title, false)
	box.Append(e.pos, false)
	box.Append(e.meshVal, false)

	e.moveBtn = ui.NewButton("Move nozzle here")
	e.moveBtn.OnClicked(func(*ui.Button) { e.move() })
	box.Append(e.moveBtn, false)

	e.nozzle = ui.NewLabel("")
	box.Append(e.nozzle, false)

	// One row per step: −step, +step. A Box per row in a single expanding
	// grid column, like the Manual Control tab: rows nested directly in the
	// vertical Box would absorb its spare height on macOS.
	adj := ui.NewGrid()
	adj.SetPadded(true)
	for r, step := range editSteps {
		row := ui.NewHorizontalBox()
		row.SetPadded(true)
		for _, b := range []struct {
			sign  string
			delta float64
		}{{"−", -step}, {"+", step}} {
			b := b
			btn := ui.NewButton(fmt.Sprintf("%s%g", b.sign, step))
			btn.OnClicked(func(*ui.Button) { e.adjust(b.delta) })
			e.stepBtns = append(e.stepBtns, btn)
			row.Append(btn, true)
		}
		adj.Append(row, 0, r, 1, 1, true, ui.AlignFill, false, ui.AlignFill)
	}
	box.Append(adj, false)

	e.zeroBtn = ui.NewButton("Move to zero point")
	e.zeroBtn.OnClicked(func(*ui.Button) { e.moveToZ(0) })
	box.Append(e.zeroBtn, false)

	e.setBtn = ui.NewButton("Set zero point")
	e.setBtn.OnClicked(func(*ui.Button) { e.setZero() })
	box.Append(e.setBtn, false)

	e.pending = ui.NewLabel("")
	box.Append(e.pending, false)
	e.printerPos = ui.NewLabel("")
	box.Append(e.printerPos, false)
	e.msg = ui.NewLabel("")
	box.Append(e.msg, false)

	group := ui.NewGroup("Selected Point")
	group.SetMargined(true)
	group.SetChild(box)
	e.refresh()
	return group
}

func (e *pointEditor) setMsg(s string) {
	if e.msg != nil {
		e.msg.SetText(s)
	}
}

// mesh returns the loaded mesh, or nil.
func (e *pointEditor) mesh() *printer.Mesh { return e.view.plot.mesh }

func (e *pointEditor) selected() (meshIdx, bool) {
	s, m := e.view.plot.sel, e.mesh()
	return s, s.OK && m != nil && s.I < m.NX && s.J < m.NY
}

// nozzleHere reports whether the nozzle is still at the selected point where
// this editor put it (nothing else has moved it since).
func (e *pointEditor) nozzleHere() bool {
	s, ok := e.selected()
	return ok && e.at == s && e.client.MotionGen() == e.atGen
}

// editable reports whether moves/edits are allowed at all, and why not.
func (e *pointEditor) editable() (bool, string) {
	v := e.view
	m := e.mesh()
	switch {
	case !v.ublConfirmed():
		return false, ""
	case v.busy:
		return false, "Busy (routine / validation pattern running)."
	case m == nil:
		return false, "Click \"Show Mesh\" to load the mesh first."
	case len(m.NaNPoints()) > 0:
		return false, "The mesh has unset points; run the routine first\n(leveling can't be enabled with an incomplete mesh)."
	}
	return true, ""
}

func enable(c interface {
	Enable()
	Disable()
}, on bool) {
	if on {
		c.Enable()
	} else {
		c.Disable()
	}
}

// refresh updates labels and buttons. UI thread only.
func (e *pointEditor) refresh() {
	if e.title == nil {
		return
	}
	// Forget the nozzle position once something else has moved the head.
	if e.at.OK && e.client.MotionGen() != e.atGen {
		e.at = meshIdx{}
		if e.view.plot.nozzle.OK {
			e.view.plot.nozzle = meshIdx{}
			e.view.redraw()
		}
	}
	can, why := e.editable()
	s, selOK := e.selected()
	here := e.nozzleHere()
	m := e.mesh()

	if !selOK {
		e.title.SetText("No point selected.\nClick a point on the heatmap.")
		e.pos.SetText("")
		e.meshVal.SetText("")
	} else {
		e.title.SetText(fmt.Sprintf("Point I%d J%d", s.I, s.J))
		e.pos.SetText(fmt.Sprintf("X %s   Y %s", fmtMM(m.PointX(s.I)), fmtMM(m.PointY(s.J))))
		e.meshVal.SetText(fmt.Sprintf("Mesh value: %.3f mm", m.Z[s.I][s.J]))
	}

	switch {
	case here:
		e.nozzle.SetText(fmt.Sprintf("Nozzle here, Z %+.3f\n(relative to the mesh; 0 = mesh value)", e.z))
	case e.at.OK && m != nil:
		e.nozzle.SetText(fmt.Sprintf("Nozzle is at point I%d J%d,\nnot the selected one.", e.at.I, e.at.J))
	default:
		e.nozzle.SetText("Nozzle: not at a mesh point.")
	}

	if here && e.z != 0 {
		nv := e.newValue(m.Z[s.I][s.J])
		e.pending.SetText(fmt.Sprintf("Set zero point → mesh value %.3f\n(%+.3f mm)", nv, nv-m.Z[s.I][s.J]))
	} else {
		e.pending.SetText("")
	}

	if p := e.reported; p != nil {
		e.printerPos.SetText(fmt.Sprintf("Printer (M114): X %.2f  Y %.2f  Z %.2f", p.X, p.Y, p.Z))
	} else {
		e.printerPos.SetText("Printer (M114): unknown")
	}

	// Show why editing is unavailable; clear that once it no longer applies.
	if why != e.whyShown {
		if why != "" || (e.msg != nil && e.msg.Text() == e.whyShown) {
			e.setMsg(why)
		}
		e.whyShown = why
	}
	enable(e.moveBtn, can && selOK)
	for _, b := range e.stepBtns {
		enable(b, can && here)
	}
	enable(e.zeroBtn, can && here && e.z != 0)
	enable(e.setBtn, can && here && e.z != 0)
}

// newValue is what "Set zero point" would store for a point whose value is
// old: the nozzle's physical height now.
func (e *pointEditor) newValue(old float64) float64 {
	fade := 0.0
	if e.fadeKnown {
		fade = e.fade
	}
	return math.Round(printer.BedHeightUnderNozzle(e.z, old, fade)*1e4) / 1e4
}

func (e *pointEditor) markNozzle() {
	e.atGen = e.client.MotionGen()
	e.view.plot.nozzle = e.at
	e.view.redraw()
}

func (e *pointEditor) move() {
	if ok, _ := e.editable(); !ok {
		return
	}
	s, ok := e.selected()
	if !ok {
		return
	}
	m := e.mesh()
	// Round targets to 0.001 mm so G-code stays short for spacings like 200/3.
	x := math.Round(m.PointX(s.I)*1000) / 1000
	y := math.Round(m.PointY(s.J)*1000) / 1000
	if err := e.client.JogToMeshPoint(x, y, editApproachZ, true); err != nil {
		e.setMsg("Move failed: " + err.Error())
		return
	}
	_ = e.client.RequestPosition()
	e.at, e.z = s, editApproachZ
	e.markNozzle()
	e.setMsg(fmt.Sprintf("Moving to X%s Y%s, Z%g (mesh applied).\nUse −/+ until the paper just drags,\nthen \"Set zero point\".", fmtMM(x), fmtMM(y), editApproachZ))
	e.refresh()
}

// adjust moves the nozzle by delta mm in Z.
func (e *pointEditor) adjust(delta float64) {
	e.moveToZ(math.Round((e.z+delta)*1e4) / 1e4)
}

// moveToZ moves the nozzle to logical Z=nz at the selected point. 0 is the
// point's current zero: where the mesh says the bed is.
func (e *pointEditor) moveToZ(nz float64) {
	if ok, _ := e.editable(); !ok || !e.nozzleHere() {
		e.refresh()
		return
	}
	if math.Abs(nz) > editMaxOffset {
		e.setMsg(fmt.Sprintf("Limited to ±%g mm from the mesh value.", editMaxOffset))
		return
	}
	if err := e.client.MoveNozzleZ(nz); err != nil {
		e.setMsg("Move failed: " + err.Error())
		return
	}
	e.z = nz
	e.markNozzle()
	e.setMsg("")
	e.refresh()
}

func (e *pointEditor) setZero() {
	if ok, _ := e.editable(); !ok || !e.nozzleHere() || e.z == 0 {
		e.refresh()
		return
	}
	s, _ := e.selected()
	m := e.mesh()
	old := m.Z[s.I][s.J]
	nv := e.newValue(old)
	// Moving to logical Z0 afterwards doesn't move the nozzle physically
	// (the new mesh value puts Z0 where the nozzle is); it just makes the
	// printer's logical position match.
	if err := e.client.SetMeshPoint(s.I, s.J, nv, true, 0); err != nil {
		e.setMsg("Set failed: " + err.Error())
		return
	}
	m.Z[s.I][s.J] = nv
	e.z = 0
	e.markNozzle()
	e.view.pointEdited(s.I, s.J)
	note := ""
	if !e.fadeKnown {
		note = "\n(Fade height unknown; assumed off.)"
	}
	e.setMsg(fmt.Sprintf("I%d J%d: %.3f → %.3f, saved to EEPROM\n(slot 0).%s", s.I, s.J, old, nv, note))
	e.refresh()
}

// connectionChanged forgets everything about the printer. UI thread.
func (e *pointEditor) connectionChanged() {
	e.at = meshIdx{}
	e.reported = nil
	e.fadeKnown = false
	e.view.plot.nozzle = meshIdx{}
	e.setMsg("")
	e.refresh()
}

// onLine runs on the serial reader goroutine.
func (e *pointEditor) onLine(line string) {
	queue := func(f func()) {
		ui.QueueMain(func() {
			f()
			e.refresh()
		})
	}
	if p, ok := printer.ParsePosition(line); ok {
		queue(func() { e.reported = &p })
		return
	}
	if h, ok := printer.ParseFadeHeight(line); ok {
		queue(func() { e.fade, e.fadeKnown = h, true })
		return
	}
	// Something else (another tab, the routine) may have moved the head.
	if g := e.client.MotionGen(); e.seenGen.Swap(g) != g {
		queue(func() {})
	}
}

// fmtMM formats a coordinate with at most 2 decimals and no trailing zeros
// (e.g. "63.75", "20", "76.67").
func fmtMM(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}
