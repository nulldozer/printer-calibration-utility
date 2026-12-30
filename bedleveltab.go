package main

import (
	"strings"

	"github.com/andlabs/ui"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

type bedLevelTab struct {
	client        *printer.Client
	hint          *ui.Label
	detectBtn     *ui.Button
	topBox        *ui.Box
	mainRow       ui.Control
	detectShown   bool
	status        *ui.Label
	runBtn        *ui.Button
	validateBtn   *ui.Button
	routineActive bool
	mesh          *meshView
	pattern       patternRun // validationpattern.go

	// groupBox's children after the status label, re-appended when the
	// probing progress bar is inserted (probeprogress.go).
	groupBox *ui.Box
	showRow  ui.Control
	plotRow  ui.Control
	probe    probeRun // probeprogress.go
}

func newBedLevelTab(client *printer.Client) *bedLevelTab {
	t := &bedLevelTab{client: client}
	client.AddBedLevelListener(t.onBedLine)
	t.mesh = newMeshView(client)
	client.AddBedLevelListener(t.onPatternLine)
	t.mesh.onLevelingChanged = func() {
		t.updateMainButtons()
		t.updateHint()
	}
	return t
}

func (t *bedLevelTab) Build() ui.Control {
	// On macOS, libui doesn't keep a nested Box at its natural height inside
	// a vertical Box (it can absorb the spare height, even when appended
	// non-stretchy), so the only Box in here is the stretchy main row; the
	// message label and "Detect again" button are plain controls.
	top := ui.NewVerticalBox()
	top.SetPadded(true)
	t.topBox = top

	t.buildHint(top) // bedlevelhint.go

	group := ui.NewGroup("Bed Leveling")
	group.SetMargined(true)
	groupBox := ui.NewVerticalBox()
	groupBox.SetPadded(true)
	t.groupBox = groupBox

	t.runBtn = ui.NewButton("Start Bed Leveling Routine")
	t.runBtn.OnClicked(func(*ui.Button) {
		if t.routineActive || t.patternActive() {
			return
		}
		t.startRoutine()
	})
	groupBox.Append(t.runBtn, false)

	t.status = ui.NewLabel("")
	groupBox.Append(t.status, false)

	t.validateBtn = ui.NewButton("Print Validation Pattern")
	t.validateBtn.OnClicked(func(*ui.Button) {
		t.startPattern()
	})
	groupBox.Append(t.validateBtn, false)

	t.showRow = t.mesh.ShowRow()
	groupBox.Append(t.showRow, false)
	// Heatmap with its legend to the right.
	plotRow := ui.NewHorizontalBox()
	plotRow.SetPadded(true)
	// The legend column ends with a width-setting label (see Legend); a
	// one-space label under the heatmap keeps both areas the same height.
	plotCol := ui.NewVerticalBox()
	plotCol.Append(t.mesh.Area(), true)
	plotCol.Append(ui.NewLabel(" "), false)
	plotRow.Append(plotCol, true)
	plotRow.Append(t.mesh.Legend(), false)
	t.plotRow = plotRow
	groupBox.Append(plotRow, true)

	group.SetChild(groupBox)

	// Side by side: routine buttons and the clickable heatmap on the left,
	// the selected point's editor on the right.
	row := ui.NewHorizontalBox()
	row.SetPadded(true)
	row.Append(group, true)
	row.Append(t.mesh.edit.Build(), false)
	t.mainRow = row
	top.Append(row, true)

	t.OnConnectionChanged(false)
	return top
}

func (t *bedLevelTab) setStatus(text string) {
	ui.QueueMain(func() {
		if t.status != nil {
			t.status.SetText(text)
		}
	})
}

func (t *bedLevelTab) startRoutine() {
	t.routineActive = true
	// Clear any leftover buffered lines so we only react to fresh output.
	t.client.ClearLineBuffer()
	t.setStatus("Running bed leveling routine...")
	if t.runBtn != nil {
		t.runBtn.Disable()
	}
	t.mesh.RoutineStarted()
	t.startProbeProgress()
	go func() {
		// Returns once the printer has acknowledged every command.
		if err := t.client.RunBedLevelingRoutine(); err != nil {
			t.finishRoutine("Bed leveling failed: " + err.Error())
			return
		}
		t.finishRoutine("Mesh saved and bed leveling activated.")
	}()
}

func (t *bedLevelTab) finishRoutine(msg string) {
	if !t.routineActive {
		return
	}
	t.routineActive = false
	t.stopProbeProgress()
	ui.QueueMain(func() {
		t.mesh.RoutineFinished()
		t.updateMainButtons()
		t.setStatus(msg)
	})
}

func (t *bedLevelTab) onBedLine(line string) {
	if !t.routineActive {
		return
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	// skip temp chatter
	if strings.HasPrefix(line, "T:") || strings.HasPrefix(line, "B:") {
		return
	}
	if t.onProbeLine(line) { // probeprogress.go
		return
	}

	if strings.Contains(line, "Probing mesh point") ||
		strings.Contains(line, "Mesh invalidated") ||
		strings.Contains(line, "Mesh saved") ||
		strings.Contains(line, "Mesh loaded") ||
		strings.Contains(strings.ToLower(line), "leveling") {
		t.setStatus(line)
	}
}

func (t *bedLevelTab) OnConnectionChanged(connected bool) {
	if !connected {
		t.finishPattern("")
	}
	ui.QueueMain(func() {
		t.mesh.SetConnected(connected) // also updates the main buttons
		if !connected && t.status != nil {
			t.status.SetText("")
		}
	})
}
