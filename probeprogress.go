package main

import (
	"fmt"
	"sync"
	"time"

	"github.com/andlabs/ui"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

// probeTick is how often the bar and time remaining are refreshed between
// "Probing mesh point" lines.
const probeTick = time.Second

// probeRun tracks G29 P1's progress during the bed leveling routine. The
// progress bar only appears once the printer has printed a "Probing mesh
// point N/M" line, so firmware that doesn't print them shows no bar, just
// the status text.
type probeRun struct {
	mu       sync.Mutex
	active   bool
	progress printer.ProbeProgress
	stop     chan struct{} // closes the ticker goroutine; nil until started

	// UI thread only.
	bar   *ui.ProgressBar
	shown bool
}

// startProbeProgress arms the tracker for a new routine. Any goroutine.
func (t *bedLevelTab) startProbeProgress() {
	t.probe.mu.Lock()
	defer t.probe.mu.Unlock()
	t.probe.active = true
	t.probe.progress = printer.ProbeProgress{}
}

// stopProbeProgress ends tracking and removes the bar. Any goroutine.
func (t *bedLevelTab) stopProbeProgress() {
	t.probe.mu.Lock()
	t.probe.active = false
	if t.probe.stop != nil {
		close(t.probe.stop)
		t.probe.stop = nil
	}
	t.probe.mu.Unlock()
	ui.QueueMain(func() { t.setProbeBarShown(false) })
}

// onProbeLine runs on the serial reader goroutine. It reports whether the
// line was a probing progress line (and so has been shown).
func (t *bedLevelTab) onProbeLine(line string) bool {
	t.probe.mu.Lock()
	if !t.probe.active || !t.probe.progress.Feed(line, time.Now()) {
		t.probe.mu.Unlock()
		return false
	}
	if t.probe.stop == nil {
		// First progress line: keep the estimate moving between lines.
		stop := make(chan struct{})
		t.probe.stop = stop
		go t.probeTicker(stop)
	}
	t.probe.mu.Unlock()
	t.refreshProbeProgress()
	return true
}

func (t *bedLevelTab) probeTicker(stop chan struct{}) {
	tick := time.NewTicker(probeTick)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			t.refreshProbeProgress()
		}
	}
}

// refreshProbeProgress shows the current estimate. Any goroutine.
func (t *bedLevelTab) refreshProbeProgress() {
	t.probe.mu.Lock()
	if !t.probe.active || !t.probe.progress.Started() {
		t.probe.mu.Unlock()
		return
	}
	p := t.probe.progress
	t.probe.mu.Unlock()

	frac, remaining, known := p.Estimate(time.Now())
	pct := int(frac * 100)
	text := fmt.Sprintf("Probing mesh point %d/%d", p.Point, p.Total)
	switch {
	case !known:
		text += ", estimating time remaining…"
	case remaining > 0:
		text += fmt.Sprintf(", about %s remaining", remaining.Round(time.Second))
	default:
		text += ", finishing…"
	}
	ui.QueueMain(func() {
		t.probe.mu.Lock()
		active := t.probe.active
		t.probe.mu.Unlock()
		if !active {
			return // finished meanwhile; don't bring the bar back
		}
		t.setProbeBarShown(true)
		t.probe.bar.SetValue(pct)
		if t.status != nil {
			t.status.SetText(text)
		}
	})
}

// setProbeBarShown inserts the bar below the status label or removes it.
// UI thread only; Build must have run.
//
// libui on macOS gives hidden controls bogus heights (see bedlevelhint.go),
// so the bar is inserted / removed instead of hidden. A Box can only append,
// so inserting means re-appending the controls that follow it.
func (t *bedLevelTab) setProbeBarShown(show bool) {
	if t.groupBox == nil || show == t.probe.shown {
		return
	}
	if t.probe.bar == nil {
		t.probe.bar = ui.NewProgressBar()
	}
	// groupBox: [run, status, validate, showRow, plotRow]
	const barIdx = 2
	if show { // -> [run, status, bar, validate, showRow, plotRow]
		for range 3 {
			t.groupBox.Delete(barIdx)
		}
		t.probe.bar.SetValue(0)
		t.groupBox.Append(t.probe.bar, false)
		t.groupBox.Append(t.validateBtn, false)
		t.groupBox.Append(t.showRow, false)
		t.groupBox.Append(t.plotRow, true)
	} else {
		t.groupBox.Delete(barIdx)
	}
	t.probe.shown = show
}
