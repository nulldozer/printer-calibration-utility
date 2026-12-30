package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andlabs/ui"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

// previewLines is how many lines of the file the preview shows.
const previewLines = 50

// printTab streams a G-code file to the printer. Its fields are only touched
// on the UI thread.
type printTab struct {
	client *printer.Client
	window *ui.Window

	pathEntry *ui.Entry
	browseBtn *ui.Button
	info      *ui.Label
	progress  *ui.ProgressBar
	status    *ui.Label
	startBtn  *ui.Button
	abortBtn  *ui.Button
	preview   *ui.MultilineEntry

	cmds      []string // commands of the loaded file
	connected bool
	cancel    context.CancelFunc // non-nil while printing
}

func newPrintTab(client *printer.Client, window *ui.Window) *printTab {
	return &printTab{client: client, window: window}
}

func (t *printTab) Build() ui.Control {
	vbox := ui.NewVerticalBox()
	vbox.SetPadded(true)

	grid := ui.NewGrid()
	grid.SetPadded(true)
	t.pathEntry = ui.NewEntry()
	t.pathEntry.SetReadOnly(true)
	t.browseBtn = ui.NewButton("Choose File…")
	t.browseBtn.OnClicked(func(*ui.Button) { t.chooseFile() })
	grid.Append(ui.NewLabel("G-code file"), 0, 0, 1, 1, false, ui.AlignFill, false, ui.AlignFill)
	grid.Append(t.pathEntry, 1, 0, 1, 1, true, ui.AlignFill, false, ui.AlignFill)
	grid.Append(t.browseBtn, 2, 0, 1, 1, false, ui.AlignFill, false, ui.AlignFill)
	vbox.Append(grid, false)

	t.info = ui.NewLabel("No file loaded.")
	vbox.Append(t.info, false)

	btnRow := ui.NewHorizontalBox()
	btnRow.SetPadded(true)
	t.startBtn = ui.NewButton("Start Print")
	t.startBtn.OnClicked(func(*ui.Button) { t.start() })
	t.abortBtn = ui.NewButton("Abort Print")
	t.abortBtn.OnClicked(func(*ui.Button) { t.abort() })
	btnRow.Append(t.startBtn, false)
	btnRow.Append(t.abortBtn, false)
	vbox.Append(btnRow, false)

	t.progress = ui.NewProgressBar()
	vbox.Append(t.progress, false)
	t.status = ui.NewLabel("")
	vbox.Append(t.status, false)

	vbox.Append(ui.NewLabel(fmt.Sprintf("First %d lines:", previewLines)), false)
	t.preview = ui.NewNonWrappingMultilineEntry()
	t.preview.SetReadOnly(true)
	vbox.Append(t.preview, true)

	t.updateButtons()
	return vbox
}

func (t *printTab) chooseFile() {
	path := ui.OpenFile(t.window)
	if path == "" {
		return
	}
	cmds, preview, err := loadGCode(path)
	if err != nil {
		ui.MsgBoxError(t.window, "Could not read file", err.Error())
		return
	}
	t.cmds = cmds
	t.pathEntry.SetText(path)
	t.preview.SetText(preview)
	t.info.SetText(fmt.Sprintf("%s: %d commands", filepath.Base(path), len(cmds)))
	t.progress.SetValue(0)
	t.status.SetText("")
	t.updateButtons()
}

// loadGCode reads the commands of a G-code file and its first previewLines
// lines as written.
func loadGCode(path string) (cmds []string, preview string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	var b strings.Builder
	sc := bufio.NewScanner(f)
	for n := 0; n < previewLines && sc.Scan(); n++ {
		b.WriteString(sc.Text())
		b.WriteByte('\n')
	}
	if err := sc.Err(); err != nil {
		return nil, "", err
	}
	if _, err := f.Seek(0, 0); err != nil {
		return nil, "", err
	}
	cmds, err = printer.ParseGCode(f)
	if err != nil {
		return nil, "", err
	}
	if len(cmds) == 0 {
		return nil, "", errors.New("the file contains no G-code commands")
	}
	return cmds, b.String(), nil
}

func (t *printTab) start() {
	if t.cancel != nil || len(t.cmds) == 0 || !t.connected {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	cmds := t.cmds
	t.progress.SetValue(0)
	t.status.SetText(fmt.Sprintf("Printing: 0 / %d", len(cmds)))
	t.updateButtons()

	begin := time.Now()
	var lastUpdate time.Time
	progress := func(done, total int) {
		// Throttle UI updates; short moves are acknowledged hundreds per second.
		now := time.Now()
		if done < total && now.Sub(lastUpdate) < 200*time.Millisecond {
			return
		}
		lastUpdate = now
		pct := done * 100 / total
		text := fmt.Sprintf("Printing: %d / %d (%d%%), %s elapsed", done, total, pct, time.Since(begin).Round(time.Second))
		ui.QueueMain(func() {
			if t.cancel == nil {
				return // finished or aborted meanwhile
			}
			t.progress.SetValue(pct)
			t.status.SetText(text)
		})
	}

	release := keepAwake()
	go func() {
		err := t.client.PrintGCode(ctx, cmds, progress)
		release()
		elapsed := time.Since(begin).Round(time.Second)
		ui.QueueMain(func() {
			t.cancel = nil
			switch {
			case err == nil:
				t.progress.SetValue(100)
				t.status.SetText(fmt.Sprintf("Finished in %s. Heaters turned off.", elapsed))
			case errors.Is(err, context.Canceled):
				t.status.SetText(fmt.Sprintf("Aborted after %s. Heaters and fan turned off.", elapsed))
			default:
				t.status.SetText("Print failed: " + err.Error())
			}
			t.updateButtons()
		})
	}()
}

func (t *printTab) abort() {
	if t.cancel == nil {
		return
	}
	t.cancel()
	t.status.SetText("Aborting…")
	t.abortBtn.Disable()
}

func (t *printTab) OnConnectionChanged(connected bool) {
	ui.QueueMain(func() {
		t.connected = connected
		t.updateButtons()
	})
}

func (t *printTab) updateButtons() {
	if t.startBtn == nil {
		return
	}
	printing := t.cancel != nil
	enable(t.startBtn, !printing && t.connected && len(t.cmds) > 0)
	enable(t.abortBtn, printing)
	enable(t.browseBtn, !printing)
}
