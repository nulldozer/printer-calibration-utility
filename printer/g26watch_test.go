package printer

import "testing"

func runWatcher(lines ...string) (bool, string, int) {
	var w G26Watcher
	for i, l := range lines {
		if done, msg := w.Feed(l); done {
			return true, msg, i
		}
	}
	return false, "", -1
}

func TestG26WatcherSuccess(t *testing.T) {
	done, msg, at := runWatcher(
		"ok", "ok", // oks from G28 / M420 before G26 runs
		"G26 starting...\r",
		"Waiting for heatup.",
		" T:180.00 /220.00 B:60.00 /60.00 @:127 B@:0",
		"echo:busy: processing",
		"ok",
		"ok", // a later command
	)
	if !done || msg != "" || at != 6 {
		t.Fatalf("done=%v msg=%q at=%d", done, msg, at)
	}
}

func TestG26WatcherErrors(t *testing.T) {
	if done, msg, _ := runWatcher("G26 starting...", "echo:Home XYZ First", "ok"); !done || msg != "Home XYZ First" {
		t.Errorf("home: %v %q", done, msg)
	}
	if done, msg, _ := runWatcher("G26 starting...", "?(R)epeat must be specified when not using an LCD.", "ok"); !done || msg == "" {
		t.Errorf("repeat: %v %q", done, msg)
	}
	if done, msg, _ := runWatcher("ok", "echo:Unknown command: \"G26 H220 P0.5 L0.15\"", "ok"); !done || msg == "" {
		t.Errorf("unknown: %v %q", done, msg)
	}
	if done, msg, _ := runWatcher("G26 starting...", "Error:Printer halted. kill() called!"); !done || msg == "" {
		t.Errorf("kill: %v %q", done, msg)
	}
	if done, _, _ := runWatcher("ok", "ok", "ok"); done {
		t.Error("oks before G26 starting must not finish")
	}
}
