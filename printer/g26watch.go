package printer

import "strings"

// G26Watcher detects when a G26 (mesh validation pattern) command has
// finished, from the serial lines that follow sending it.
//
// Signal (Marlin source):
//   - G26 always prints "G26 starting..." first thing
//     (Marlin/src/gcode/bedlevel/G26.cpp, GcodeSuite::G26).
//   - Every exit path of G26, including the early "?..." parameter errors and
//     homing_needed_error() ("echo:Home XYZ First", module/motion.cpp), simply
//     returns; the queue then prints exactly one "ok" for the command
//     (gcode.cpp process_parsed_command -> queue.ok_to_send(), which runs
//     after the command has executed).
//   - While G26 runs (heating, priming, printing) no other queued command is
//     processed, so no other "ok" can appear. Temperature reports during
//     heat-up and "echo:busy: processing" keepalives don't start with "ok".
//
// So: the first line starting with "ok" after "G26 starting..." marks the
// end. If G26 isn't compiled in, Marlin prints `Unknown command: "G26..."`.
// A kill ("Printer halted. kill() called!") also ends it.
type G26Watcher struct {
	started bool
	errMsg  string
}

// Feed processes one line. done reports completion; errMsg is non-empty if
// G26 reported a problem.
func (w *G26Watcher) Feed(line string) (done bool, errMsg string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return false, ""
	}
	if strings.Contains(line, "Printer halted") || strings.Contains(line, "kill() called") {
		return true, line
	}
	if !w.started {
		if strings.Contains(line, "G26 starting") {
			w.started = true
			return false, ""
		}
		if strings.Contains(line, "Unknown command") && strings.Contains(strings.ToUpper(line), "G26") {
			return true, line
		}
		return false, ""
	}
	if strings.HasPrefix(line, "ok") {
		return true, w.errMsg
	}
	if w.errMsg == "" {
		lower := strings.ToLower(line)
		if strings.HasPrefix(line, "?") || strings.HasPrefix(lower, "error:") ||
			(strings.Contains(lower, "home") && strings.Contains(lower, "first")) {
			w.errMsg = strings.TrimPrefix(line, "echo:")
		}
	}
	return false, ""
}
