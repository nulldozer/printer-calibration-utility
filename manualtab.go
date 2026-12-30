package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/andlabs/ui"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

// manualTab jogs the extruder and the gantry axes by hand.
type manualTab struct {
	client    *printer.Client
	hint      *ui.Label
	feedEntry *ui.Entry
	buttons   []*ui.Button // every button enabled only while connected
	connected bool
	blocked   bool
	lastErr   string // last failed command group, shown in the hint
}

func newManualTab(client *printer.Client) *manualTab {
	return &manualTab{client: client}
}

func (t *manualTab) Build() ui.Control {
	vbox := ui.NewVerticalBox()
	vbox.SetPadded(true)

	t.hint = ui.NewLabel("")
	vbox.Append(t.hint, false)

	vbox.Append(t.buildExtruder(), false)
	vbox.Append(t.buildGantry(), false)

	t.OnConnectionChanged(false)
	return vbox
}

func (t *manualTab) newButton(label string, f func()) *ui.Button {
	btn := ui.NewButton(label)
	btn.OnClicked(func(*ui.Button) { f() })
	t.buttons = append(t.buttons, btn)
	return btn
}

func (t *manualTab) buildExtruder() ui.Control {
	group := ui.NewGroup("Extruder")
	group.SetMargined(true)
	box := ui.NewVerticalBox()
	box.SetPadded(true)

	feedRow := ui.NewHorizontalBox()
	feedRow.SetPadded(true)
	feedRow.Append(ui.NewLabel("Feedrate (mm/min)"), false)
	t.feedEntry = ui.NewEntry()
	t.feedEntry.SetText("100")
	feedRow.Append(t.feedEntry, true)
	box.Append(feedRow, false)

	for _, d := range []float64{10, 2, 1, -1, -2, -10} {
		d := d
		box.Append(t.newButton(fmt.Sprintf("%+.0f", d), func() { t.moveExtruder(d) }), false)
	}

	box.Append(t.newButton("Disable Extruder Stepper", func() {
		t.send("M18 E")
	}), false)

	group.SetChild(box)
	return group
}

func (t *manualTab) buildGantry() ui.Control {
	group := ui.NewGroup("Gantry")
	group.SetMargined(true)
	box := ui.NewVerticalBox()
	box.SetPadded(true)

	// One column per axis, side by side in a horizontal Box: libui gives a
	// Box's stretchy children equal widths, so the columns line up. (Six
	// expanding grid columns plus spanning cells sized the columns unevenly
	// on macOS and redrew them wrongly after a resize.) Each column lists
	// its moves from the largest positive at the top to the largest
	// negative at the bottom.
	xy := []float64{50, 10, 1, -1, -10, -50}
	axes := []struct {
		axis   string
		deltas []float64
		feed   int
	}{
		{"X", xy, printer.JogFeedXY},
		{"Y", xy, printer.JogFeedXY},
		{"Z", []float64{2, 0.1, 0.05, -0.05, -0.1, -2}, printer.JogFeedZ},
	}
	cols := ui.NewHorizontalBox()
	cols.SetPadded(true)
	for _, a := range axes {
		a := a
		col := ui.NewVerticalBox()
		col.SetPadded(true)
		col.Append(ui.NewLabel(a.axis), false)
		for _, d := range a.deltas {
			d := d
			col.Append(t.newButton(fmt.Sprintf("%+g", d), func() { t.jog(a.axis, d, a.feed) }), false)
		}
		cols.Append(col, true)
	}
	box.Append(cols, false)

	actions := ui.NewHorizontalBox()
	actions.SetPadded(true)
	actions.Append(t.newButton("Home All Axes", func() { t.send("G28") }), true)
	actions.Append(t.newButton("Disable X/Y Motors", func() { t.send("M18 X Y") }), true)
	box.Append(actions, false)

	group.SetChild(box)
	return group
}

// send queues cmds as one group (the client keeps each group together and
// sends groups in click order, so every click moves) and shows a failure in
// the hint until a later group succeeds.
func (t *manualTab) send(cmds ...string) {
	done := t.client.Send(cmds...)
	go func() {
		err := <-done
		ui.QueueMain(func() {
			if err != nil {
				t.lastErr = fmt.Sprintf("%s failed: %v", strings.Join(cmds, ", "), err)
			} else {
				t.lastErr = ""
			}
			t.updateHint()
		})
	}()
}

// jog moves one axis by delta mm relative to where it is. Keeping within the
// travel limits is left to the firmware (Marlin's software endstops): not
// every printer reports its limits.
func (t *manualTab) jog(axis string, delta float64, feed int) {
	t.send("G91", fmt.Sprintf("G1 %s%g F%d", axis, delta, feed), "G90")
}

func (t *manualTab) moveExtruder(distance float64) {
	feed := strings.TrimSpace(t.feedEntry.Text())
	if feed == "" {
		return
	}
	fr, err := strconv.ParseFloat(feed, 64)
	if err != nil || fr <= 0 {
		return
	}
	t.send("M83", "G92 E0", fmt.Sprintf("G1 E%.3f F%.0f", distance, fr), "G90", "M82")
}

// updateHint shows the most relevant state. UI thread only, like every
// field of manualTab.
func (t *manualTab) updateHint() {
	msg := ""
	switch {
	case !t.connected:
		msg = "Connect first to move the extruder or gantry."
	case t.lastErr != "":
		msg = t.lastErr
	case t.blocked:
		msg = "Hotend is not preheated."
	}
	if t.hint != nil {
		t.hint.SetText(msg)
	}
}

func (t *manualTab) OnConnectionChanged(connected bool) {
	ui.QueueMain(func() {
		t.connected = connected
		for _, b := range t.buttons {
			if connected {
				b.Enable()
			} else {
				b.Disable()
			}
		}
		if !connected {
			t.blocked = false
			t.lastErr = ""
		}
		t.updateHint()
	})
}

// SetColdBlocked is called when the printer reports cold extrusion prevention.
func (t *manualTab) SetColdBlocked(blocked bool) {
	ui.QueueMain(func() {
		t.blocked = blocked
		t.updateHint()
	})
}
