package main

import "github.com/andlabs/ui"

// buildHint adds the message at the top of the Bed Leveling tab. A
// "Detect again" button is inserted below it only when the leveling type
// couldn't be confirmed.
//
// Layout notes (libui on macOS): hidden controls and nested Boxes inside a
// vertical Box get bogus layout constraints and balloon to hundreds of
// pixels, so the label and button are direct children of the tab's top Box,
// and the button is inserted / removed instead of hidden. A Box can only
// append, so inserting the button means re-appending the main row after it.
func (t *bedLevelTab) buildHint(parent *ui.Box) {
	t.hint = ui.NewLabel("")
	parent.Append(t.hint, false)
	t.detectBtn = ui.NewButton("Detect again")
	t.detectBtn.OnClicked(func(*ui.Button) { t.mesh.DetectAgain() })
}

// updateHint refreshes the top message. UI thread only; Build must have run.
func (t *bedLevelTab) updateHint() {
	if t.hint == nil || t.topBox == nil || t.mainRow == nil {
		return
	}
	msg, retry := t.mesh.Hint()
	t.hint.SetText(msg)
	switch {
	case retry && !t.detectShown: // [hint, row] -> [hint, button, row]
		t.topBox.Delete(1)
		t.topBox.Append(t.detectBtn, false)
		t.topBox.Append(t.mainRow, true)
		t.detectShown = true
	case !retry && t.detectShown: // [hint, button, row] -> [hint, row]
		t.topBox.Delete(1)
		t.detectShown = false
	}
}
