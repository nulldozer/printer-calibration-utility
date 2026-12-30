package main

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/andlabs/ui"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

const (
	// Connecting reboots the board; Marlin's boot banner has no reliable
	// final line (it depends on SD, EEPROM, LCD... options), so wait until
	// the serial line has been quiet for bootQuiet. If nothing arrives at
	// all (board didn't reset), go ahead after bootNoData; never wait
	// longer than bootMax.
	bootQuiet  = 1500 * time.Millisecond
	bootNoData = 4 * time.Second
	bootMax    = 15 * time.Second

	// detectTimeout bounds the wait for M420 V's response.
	detectTimeout = 8 * time.Second
	detectTries   = 2
)

type detectState int

const (
	detectIdle    detectState = iota
	detectPending             // M420 V sent, waiting
	detectDone                // levelType is the answer
	detectFailed              // no answer; not confirmed
)

// meshView owns the "Mesh Viewer" group (Show Mesh + plot), the jog grid's
// geometry, and the detection of the printer's leveling type and mesh
// geometry from the serial stream.
type meshView struct {
	client *printer.Client
	plot   *meshPlot
	area   *ui.Area
	legend *ui.Area

	legendSpacer *ui.Label
	legendLines  int
	showBtn      *ui.Button
	info         *ui.Label
	edit         *pointEditor

	// Serial-goroutine state, guarded by mu.
	mu       sync.Mutex
	parser   printer.MeshReportParser
	detector printer.LevelingDetector

	lastLine atomic.Int64 // unix nanos of the last received line
	connGen  atomic.Int64 // incremented on every (dis)connect

	// Set when the routine starts: the next CSV report is the post-P1 snapshot.
	snapshotPending atomic.Bool

	storePath string

	// UI-thread state.
	connected bool
	busy      bool
	levelType printer.LevelingType
	detect    detectState
	detectTry int
	geom      *printer.Geometry
	soft      *printer.SoftLimits

	// onLevelingChanged is called (UI thread) when what the printer
	// supports may have changed, so the tab can update its buttons.
	onLevelingChanged func()
}

func newMeshView(client *printer.Client) *meshView {
	v := &meshView{client: client, plot: &meshPlot{}}
	v.edit = newPointEditor(client, v)
	v.plot.onSelect = func(int, int) { v.edit.refresh() }
	if p, err := printer.DefaultGuessedPointsPath(); err == nil {
		v.storePath = p
		if g, err := printer.LoadGuessedPoints(p); err == nil {
			v.plot.guessed = g
		}
	}
	v.plot.empty = placeholderText(false, false)
	client.AddBedLevelListener(v.onLine)
	return v
}

// placeholderText is shown in the plot and the jog area until the mesh
// geometry is known.
func placeholderText(connected, unavailable bool) string {
	switch {
	case !connected:
		return "Connect / Show Mesh to load the mesh grid."
	case unavailable:
		return "Bed leveling is unavailable (see the message at the top)."
	}
	return "Show Mesh to load the mesh grid."
}

// ShowRow returns the "Show Mesh" button and info label.
func (v *meshView) ShowRow() ui.Control {
	box := ui.NewHorizontalBox()
	box.SetPadded(true)
	v.showBtn = ui.NewButton("Show Mesh")
	v.showBtn.OnClicked(func(*ui.Button) { v.showMesh() })
	box.Append(v.showBtn, false)
	v.info = ui.NewLabel("")
	box.Append(v.info, true)
	v.updateButton()
	v.updateInfo()
	return box
}

// Area returns the heatmap (click a mesh point to select it). Append it
// stretchy.
func (v *meshView) Area() ui.Control {
	v.area = ui.NewArea(v.plot)
	return v.area
}

// Legend returns the heatmap's legend: a separate Area drawing a vertical
// list, meant to go to the right of the heatmap. libui on macOS gives an
// Area no natural size (a non-stretchy one collapses to 0px), so it sits in
// a vertical box above an invisible label whose width (figure spaces) sets
// the column's width; the Area stretches to fill it.
func (v *meshView) Legend() ui.Control {
	v.legend = ui.NewArea(&meshLegend{plot: v.plot})
	col := ui.NewVerticalBox()
	col.Append(v.legend, true)
	col.Append(ui.NewLabel(strings.Repeat("\u2007", legendSpacerChars)), false)
	return col
}

// legendSpacerChars figure spaces (about 8px each in the system font; ~140px) give
// the legend column its width.
const legendSpacerChars = 17

// ublConfirmed reports whether the printer was positively detected as UBL.
// Nothing UBL-specific (G29, M420 L0, the jog moves) is sent otherwise.
func (v *meshView) ublConfirmed() bool {
	return v.connected && v.levelType == printer.LevelingUBL
}

// unavailable reports that detection finished without confirming UBL.
func (v *meshView) unavailable() bool {
	return v.detect == detectFailed ||
		(v.detect == detectDone && v.levelType != printer.LevelingUBL)
}

// UBLActionsAllowed is used by the tab for the routine and validation
// pattern buttons. UI thread only.
func (v *meshView) UBLActionsAllowed() bool { return v.ublConfirmed() }

// Hint returns the message for the top of the tab and whether the "Detect
// again" button should be shown. UI thread only.
func (v *meshView) Hint() (string, bool) {
	switch {
	case !v.connected:
		return "Connect first to run bed leveling.", false
	case v.levelType == printer.LevelingUBL:
		return "", false
	case v.detect == detectDone && v.levelType == printer.LevelingNotUBL:
		return "This printer doesn't use Unified Bed Leveling (UBL) and isn't supported. Bed leveling is disabled.", false
	case v.unavailable():
		return "Couldn't detect the bed leveling type (no recognisable answer to M420 V). Bed leveling is disabled.", true
	}
	return "Detecting the bed leveling type (M420 V)\u2026", false
}

// DetectAgain re-sends M420 V. UI thread only.
func (v *meshView) DetectAgain() {
	if !v.connected || v.detect == detectPending {
		return
	}
	v.detect, v.detectTry = detectIdle, 0
	v.startDetect()
}

func (v *meshView) updateButton() {
	ok := v.ublConfirmed()
	if v.showBtn != nil {
		if ok && !v.busy {
			v.showBtn.Enable()
		} else {
			v.showBtn.Disable()
		}
	}
	v.edit.refresh()
}

func (v *meshView) setInfo(msg string) {
	if v.info != nil {
		v.info.SetText(msg)
	}
}

func (v *meshView) updateInfo() {
	g := v.plot.guessed
	switch m := v.plot.mesh; {
	case m == nil && v.geom != nil:
		v.setInfo("Mesh grid: " + v.geom.String() + ".")
	case m == nil:
		v.setInfo("")
	default:
		txt := fmt.Sprintf("Mesh %s loaded %s.", m.Geometry.String(), time.Now().Format("15:04:05"))
		if g.Matches(m) {
			txt += fmt.Sprintf(" %d point(s) guessed by G29 P3.", len(g.Points))
		} else {
			txt += " Guessed points unknown (run the routine to record them)."
		}
		v.setInfo(txt)
	}
}

func (v *meshView) redraw() {
	if v.area != nil {
		v.area.QueueRedrawAll()
	}
	if v.legend != nil {
		v.legend.QueueRedrawAll()
	}
}

func (v *meshView) levelingChanged() {
	v.updateButton()
	if v.onLevelingChanged != nil {
		v.onLevelingChanged()
	}
}

// SetConnected must be called on the UI thread.
func (v *meshView) SetConnected(c bool) {
	wasConnected := v.connected
	v.connected = c
	if c != wasConnected {
		// Connecting reboots the board and may even be a different printer:
		// forget everything learned from the previous connection.
		gen := v.connGen.Add(1)
		v.mu.Lock()
		v.parser.Reset()
		v.detector.Disarm()
		v.mu.Unlock()
		v.levelType = printer.LevelingUnknown
		v.detect, v.detectTry = detectIdle, 0
		v.geom, v.soft = nil, nil
		v.plot.mesh = nil
		v.plot.sel = meshIdx{}
		v.plot.empty = placeholderText(c, false)
		v.edit.connectionChanged()
		v.updateInfo()
		v.redraw()
		if c {
			v.lastLine.Store(0)
			go v.waitForBoot(gen)
		}
	}
	v.levelingChanged()
}

// waitForBoot runs on its own goroutine, then starts the automatic detection.
func (v *meshView) waitForBoot(gen int64) {
	start := time.Now()
	for {
		time.Sleep(200 * time.Millisecond)
		if v.connGen.Load() != gen {
			return
		}
		now := time.Now()
		last := v.lastLine.Load()
		ready := now.Sub(start) >= bootMax
		if last == 0 {
			ready = ready || now.Sub(start) >= bootNoData
		} else {
			ready = ready || now.Sub(time.Unix(0, last)) >= bootQuiet
		}
		if ready {
			ui.QueueMain(func() {
				if v.connGen.Load() == gen && v.detect == detectIdle {
					v.startDetect()
				}
			})
			return
		}
	}
}

// startDetect sends M420 V (and M211) and arms the detector. UI thread.
func (v *meshView) startDetect() {
	if !v.connected || v.detect == detectPending {
		return
	}
	v.detect = detectPending
	v.detectTry++
	v.mu.Lock()
	v.detector.Arm()
	v.mu.Unlock()
	v.levelingChanged()
	if err := v.client.RequestLevelingInfo(); err != nil {
		v.detectFailed("Could not query printer: " + err.Error())
		return
	}
	gen, try := v.connGen.Load(), v.detectTry
	time.AfterFunc(detectTimeout, func() {
		ui.QueueMain(func() {
			if v.connGen.Load() != gen || v.detect != detectPending || v.detectTry != try {
				return
			}
			v.mu.Lock()
			v.detector.Disarm()
			v.mu.Unlock()
			if v.detectTry < detectTries {
				v.detect = detectIdle
				v.startDetect()
				return
			}
			v.detectFailed("No answer to M420 V.")
		})
	})
}

// detectFailed: no (usable) answer. Everything stays disabled until a
// successful "Detect again".
func (v *meshView) detectFailed(msg string) {
	v.detect = detectFailed
	v.setInfo(msg)
	v.markUnavailable()
	v.levelingChanged()
}

func (v *meshView) markUnavailable() {
	msg := placeholderText(true, true)
	v.geom = nil
	v.plot.mesh = nil
	v.plot.sel, v.plot.nozzle = meshIdx{}, meshIdx{}
	v.plot.empty = msg
	v.redraw()
}

// onDetected handles a leveling type report. UI thread.
func (v *meshView) onDetected(t printer.LevelingType) {
	if !v.connected {
		return
	}
	if t == printer.LevelingUBL {
		wasUBL := v.levelType == printer.LevelingUBL
		v.levelType, v.detect = t, detectDone
		if !wasUBL {
			v.setInfo("")
			v.updateInfo()
			if v.geom == nil {
				// M420 V's map normally provided it already; G29 is safe now.
				_ = v.client.RequestGeometry()
			}
		}
		v.levelingChanged()
		return
	}
	v.levelType, v.detect = t, detectDone
	v.setInfo("")
	v.markUnavailable()
	v.levelingChanged()
}

// showMesh handles the Show Mesh button (enabled only for confirmed UBL).
// UI thread.
func (v *meshView) showMesh() {
	v.snapshotPending.Store(false)
	if v.ublConfirmed() {
		v.requestMesh()
	}
}

func (v *meshView) requestMesh() {
	if err := v.client.RequestStoredMesh(); err != nil {
		v.setInfo("Show mesh failed: " + err.Error())
		return
	}
	v.setInfo("Requested stored mesh (M420 L0, G29 T, G29 T1)...")
}

// RoutineStarted must be called on the UI thread before commands are sent.
func (v *meshView) RoutineStarted() {
	v.snapshotPending.Store(true)
	v.busy = true
	v.levelingChanged()
}

// SetBusy disables the Show Mesh and editor buttons while something long-running
// (the validation pattern) is in progress. UI thread only.
func (v *meshView) SetBusy(b bool) {
	v.busy = b
	v.updateButton()
}

// RoutineFinished must be called on the UI thread.
func (v *meshView) RoutineFinished() {
	// If the snapshot never arrived (failure/timeout), don't let a later
	// "Show mesh" report be mistaken for it.
	v.snapshotPending.Store(false)
	v.busy = false
	v.updateButton()
}

// setGeometry applies a newly reported geometry. UI thread.
func (v *meshView) setGeometry(g printer.Geometry) {
	if v.unavailable() || (v.geom != nil && *v.geom == g) {
		return
	}
	v.geom = &g
	v.plot.sel, v.plot.nozzle = meshIdx{}, meshIdx{}
	if v.plot.mesh != nil && v.plot.mesh.Geometry != g {
		v.plot.mesh = nil
	}
	v.plot.empty = ""
	v.updateExtents()
	v.updateInfo()
	v.redraw()
	v.levelingChanged()
}

func (v *meshView) updateExtents() {
	if v.geom != nil {
		v.plot.extents = printer.PlotExtents(*v.geom, v.soft)
	}
}

// onLine runs on the serial reader goroutine.
func (v *meshView) onLine(line string) {
	v.lastLine.Store(time.Now().UnixNano())
	gen := v.connGen.Load()

	v.mu.Lock()
	lt, detected := v.detector.Feed(line)
	ev := v.parser.Feed(line)
	v.mu.Unlock()
	soft, softOK := printer.ParseSoftLimits(line)

	queue := func(f func()) {
		ui.QueueMain(func() {
			if v.connGen.Load() == gen {
				f()
			}
		})
	}
	if detected {
		queue(func() { v.onDetected(lt) })
	}
	if softOK {
		queue(func() {
			v.soft = soft
			v.updateExtents()
			v.redraw()
		})
	}
	if ev.Err != nil {
		queue(func() { v.setInfo("Could not parse mesh report: " + ev.Err.Error()) })
		return
	}
	if ev.Geometry != nil {
		g := *ev.Geometry
		queue(func() { v.setGeometry(g) })
	}
	m := ev.Mesh
	if m == nil {
		return
	}
	if v.snapshotPending.CompareAndSwap(true, false) {
		g := printer.NewGuessedPoints(m)
		var saveErr error
		if v.storePath != "" && m.Bounded {
			saveErr = printer.SaveGuessedPoints(v.storePath, g)
		}
		queue(func() {
			v.plot.guessed = g
			v.plot.mesh = nil // old mesh no longer matches; final report follows
			v.updateInfo()
			v.edit.refresh()
			if !m.Bounded {
				v.setInfo("Mesh geometry unknown (no G29 T report); guessed points not saved.")
			} else if saveErr != nil {
				v.setInfo("Could not save guessed points: " + saveErr.Error())
			}
			v.redraw()
		})
		return
	}
	queue(func() {
		if v.unavailable() {
			return
		}
		if !m.Bounded {
			v.setInfo(fmt.Sprintf("Received a %dx%d mesh but its geometry is unknown (no matching G29 T report).", m.NX, m.NY))
			return
		}
		v.plot.mesh = m
		v.updateExtents()
		v.updateInfo()
		v.redraw()
		v.edit.refresh()
	})
}

// pointEdited records a hand-edited mesh point (already updated in
// plot.mesh) and saves the record. UI thread.
func (v *meshView) pointEdited(i, j int) {
	m := v.plot.mesh
	if m == nil {
		return
	}
	v.plot.guessed = v.plot.guessed.WithEdited(m, i, j)
	if v.storePath != "" {
		if err := printer.SaveGuessedPoints(v.storePath, v.plot.guessed); err != nil {
			v.setInfo("Could not save the edited-points record: " + err.Error())
		}
	}
	v.redraw()
}
