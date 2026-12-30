package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/andlabs/ui"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

type tempTab struct {
	client     *printer.Client
	hint       *ui.Label
	hotLabel   *ui.Label
	bedLabel   *ui.Label
	hotEntry   *ui.Entry
	bedEntry   *ui.Entry
	startBtn   *ui.Button
	stopBtn    *ui.Button
	hotBtn     *ui.Button
	bedBtn     *ui.Button
	monitoring bool

	hotPlot, bedPlot *tempPlot
	plotArea         *ui.Area
}

func newTempTab(client *printer.Client) *tempTab {
	t := &tempTab{client: client, hotPlot: newTempPlot("Hotend"), bedPlot: newTempPlot("Bed")}
	client.AddTempListener(t.onTempUpdate)
	return t
}

func (t *tempTab) Build() ui.Control {
	vbox := ui.NewVerticalBox()
	vbox.SetPadded(true)

	t.hint = ui.NewLabel("")
	vbox.Append(t.hint, false)

	btnRow := ui.NewHorizontalBox()
	btnRow.SetPadded(true)
	t.startBtn = ui.NewButton("Start Monitoring")
	t.startBtn.OnClicked(func(*ui.Button) {
		t.monitoring = true
		_ = t.client.StartTempMonitoring()
	})
	t.stopBtn = ui.NewButton("Stop Monitoring")
	t.stopBtn.OnClicked(func(*ui.Button) {
		t.monitoring = false
		_ = t.client.StopTempMonitoring()
		t.resetLabels()
	})
	btnRow.Append(t.startBtn, false)
	btnRow.Append(t.stopBtn, false)
	vbox.Append(btnRow, false)

	grid := ui.NewGrid()
	grid.SetPadded(true)

	t.hotEntry = ui.NewEntry()
	t.hotEntry.SetText("210")
	t.hotBtn = ui.NewButton("Preheat Hotend")
	t.hotBtn.OnClicked(func(*ui.Button) {
		t.preheatHotend()
	})
	t.hotLabel = ui.NewLabel("? / ?")

	t.bedEntry = ui.NewEntry()
	t.bedEntry.SetText("60")
	t.bedBtn = ui.NewButton("Preheat Bed")
	t.bedBtn.OnClicked(func(*ui.Button) {
		t.preheatBed()
	})
	t.bedLabel = ui.NewLabel("? / ?")

	grid.Append(ui.NewLabel("Hotend"), 0, 0, 1, 1, false, ui.AlignFill, false, ui.AlignFill)
	grid.Append(t.hotLabel, 1, 0, 1, 1, false, ui.AlignStart, false, ui.AlignFill)
	grid.Append(t.hotEntry, 2, 0, 1, 1, true, ui.AlignFill, false, ui.AlignFill)
	grid.Append(t.hotBtn, 3, 0, 1, 1, false, ui.AlignFill, false, ui.AlignFill)

	grid.Append(ui.NewLabel("Bed"), 0, 1, 1, 1, false, ui.AlignFill, false, ui.AlignFill)
	grid.Append(t.bedLabel, 1, 1, 1, 1, false, ui.AlignStart, false, ui.AlignFill)
	grid.Append(t.bedEntry, 2, 1, 1, 1, true, ui.AlignFill, false, ui.AlignFill)
	grid.Append(t.bedBtn, 3, 1, 1, 1, false, ui.AlignFill, false, ui.AlignFill)

	// The plots are one Area in an expanding grid row. Appended stretchy to
	// vbox (directly or in a Box, even inside the grid) they squeezed the
	// grid's entries on macOS, and as two expanding grid rows the second got
	// no height.
	t.plotArea = ui.NewArea(tempPlots{t.hotPlot, t.bedPlot})
	grid.Append(t.plotArea, 0, 2, 4, 1, true, ui.AlignFill, true, ui.AlignFill)

	vbox.Append(grid, true)

	t.OnConnectionChanged(false)
	return vbox
}

func (t *tempTab) onTempUpdate(hCurrent, hTarget, bCurrent, bTarget, hPower, bPower string) {
	if !t.monitoring {
		return
	}
	now := time.Now()
	ui.QueueMain(func() {
		addSample(t.hotPlot, now, hCurrent, hTarget, hPower)
		addSample(t.bedPlot, now, bCurrent, bTarget, bPower)
		if t.plotArea != nil {
			t.plotArea.QueueRedrawAll()
		}
		if t.hotLabel != nil {
			t.hotLabel.SetText(fmt.Sprintf("%s / %s", hCurrent, hTarget))
		}
		if t.bedLabel != nil {
			t.bedLabel.SetText(fmt.Sprintf("%s / %s", bCurrent, bTarget))
		}
	})
}

// addSample records a reading on p. A report can carry only one heater, so
// an empty current value is skipped. A missing power value is NaN.
func addSample(p *tempPlot, now time.Time, current, target, power string) {
	cur, err := strconv.ParseFloat(strings.TrimSpace(current), 64)
	if err != nil {
		return
	}
	tgt, err := strconv.ParseFloat(strings.TrimSpace(target), 64)
	if err != nil {
		tgt = math.NaN()
	}
	pow, err := strconv.ParseFloat(strings.TrimSpace(power), 64)
	if err != nil {
		pow = math.NaN()
	}
	p.Add(tempSample{t: now, current: cur, target: tgt, power: pow})
}

func (t *tempTab) resetLabels() {
	ui.QueueMain(func() {
		if t.hotLabel != nil {
			t.hotLabel.SetText("? / ?")
		}
		if t.bedLabel != nil {
			t.bedLabel.SetText("? / ?")
		}
	})
}

func (t *tempTab) preheatHotend() {
	val := strings.TrimSpace(t.hotEntry.Text())
	if val == "" {
		return
	}
	temp, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return
	}
	_ = t.client.PreheatHotend(temp)
}

func (t *tempTab) preheatBed() {
	val := strings.TrimSpace(t.bedEntry.Text())
	if val == "" {
		return
	}
	temp, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return
	}
	_ = t.client.PreheatBed(temp)
}

func (t *tempTab) OnConnectionChanged(connected bool) {
	ui.QueueMain(func() {
		if t.hint != nil {
			if connected {
				t.hint.SetText("")
			} else {
				t.hint.SetText("Connect first to control temperatures.")
			}
		}
		for _, btn := range []*ui.Button{t.startBtn, t.stopBtn, t.hotBtn, t.bedBtn} {
			if btn == nil {
				continue
			}
			if connected {
				btn.Enable()
			} else {
				btn.Disable()
			}
		}
	})
}
