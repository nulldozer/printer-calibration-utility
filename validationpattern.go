package main

import (
	"sync"
	"time"

	"github.com/andlabs/ui"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

// patternTimeout is the fallback after which the controls are re-enabled if
// no G26 completion was seen (heat-up plus a full 5x5 pattern is well under).
const patternTimeout = 60 * time.Minute

// patternRun tracks a running validation pattern (G28, M420 L0, G26).
type patternRun struct {
	mu      sync.Mutex
	active  bool
	watcher printer.G26Watcher
	timer   *time.Timer
}

func (t *bedLevelTab) patternActive() bool {
	t.pattern.mu.Lock()
	defer t.pattern.mu.Unlock()
	return t.pattern.active
}

// startPattern runs on the UI thread.
func (t *bedLevelTab) startPattern() {
	t.pattern.mu.Lock()
	if t.pattern.active || t.routineActive {
		t.pattern.mu.Unlock()
		return
	}
	t.pattern.active = true
	t.pattern.watcher = printer.G26Watcher{}
	t.pattern.timer = time.AfterFunc(patternTimeout, func() {
		t.finishPattern("Validation pattern: no completion seen after 60 min; controls re-enabled.")
	})
	t.pattern.mu.Unlock()

	for _, b := range []*ui.Button{t.runBtn, t.validateBtn} {
		if b != nil {
			b.Disable()
		}
	}
	t.mesh.SetBusy(true)
	if t.status != nil {
		t.status.SetText("Printing validation pattern…")
	}
	if err := t.client.PrintValidationPattern(); err != nil {
		t.finishPattern("Validation pattern failed: " + err.Error())
	}
}

// onPatternLine runs on the serial reader goroutine.
func (t *bedLevelTab) onPatternLine(line string) {
	t.pattern.mu.Lock()
	if !t.pattern.active {
		t.pattern.mu.Unlock()
		return
	}
	done, errMsg := t.pattern.watcher.Feed(line)
	t.pattern.mu.Unlock()
	if !done {
		return
	}
	if errMsg != "" {
		t.finishPattern("Validation pattern stopped: " + errMsg)
	} else {
		t.finishPattern("Validation pattern finished.")
	}
}

// finishPattern may be called from any goroutine; only the first call for a
// run has an effect.
func (t *bedLevelTab) finishPattern(msg string) {
	t.pattern.mu.Lock()
	if !t.pattern.active {
		t.pattern.mu.Unlock()
		return
	}
	t.pattern.active = false
	if t.pattern.timer != nil {
		t.pattern.timer.Stop()
		t.pattern.timer = nil
	}
	t.pattern.mu.Unlock()

	ui.QueueMain(func() {
		t.mesh.SetBusy(false)
		t.updateMainButtons()
		if t.status != nil && msg != "" {
			t.status.SetText(msg)
		}
	})
}

// updateMainButtons enables the routine and validation pattern buttons only
// when connected, idle, and the printer is confirmed UBL: both send UBL-only
// commands (G29 P1/P3/S0/T1, M420 L0). UI thread only.
func (t *bedLevelTab) updateMainButtons() {
	on := t.mesh.UBLActionsAllowed() && !t.routineActive && !t.patternActive()
	for _, b := range []*ui.Button{t.runBtn, t.validateBtn} {
		if b == nil {
			continue
		}
		if on {
			b.Enable()
		} else {
			b.Disable()
		}
	}
}
