package main

import (
	"strings"
	"sync"
)

// The serial monitor shows only the end of the log. NSTextView walks every
// laid-out line on each append: at 350,000 lines (a long print) one "ok"
// blocked the UI thread for about 85 ms, longer than the time between "ok"s,
// so the app hung for good. The whole session is in the session log file.
const (
	logMaxLines  = 3000 // trim once more than this many lines are shown...
	logKeepLines = 2000 // ...to this many, so that trimming is rare
	logMaxBytes  = 512 * 1024
	logKeepBytes = 256 * 1024 // for output without newlines (wrong baud rate)
)

// logBuffer collects log text between UI updates, so that the number of
// updates doesn't depend on how fast text arrives, and bounds what is shown.
type logBuffer struct {
	mu        sync.Mutex
	pending   string // not shown yet
	shown     string // what the text box contains
	scheduled bool   // an update is on its way
}

// add buffers text. It reports whether the caller must schedule an update;
// there is never more than one outstanding, however slow the UI is.
func (b *logBuffer) add(text string) (schedule bool) {
	if text == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pending += text
	if len(b.pending) > logMaxBytes {
		b.pending = logTail(b.pending)
	}
	schedule = !b.scheduled
	b.scheduled = true
	return schedule
}

// take returns the text to show: to append, or with replace set, to show
// instead of the current text.
func (b *logBuffer) take() (text string, replace bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	text, b.pending, b.scheduled = b.pending, "", false
	b.shown += text
	if len(b.shown) > logMaxBytes || strings.Count(b.shown, "\n") > logMaxLines {
		b.shown = logTail(b.shown)
		return b.shown, true
	}
	return text, false
}

// logTail returns the last logKeepLines lines of s, at most logKeepBytes.
func logTail(s string) string {
	if len(s) > logKeepBytes {
		s = s[len(s)-logKeepBytes:]
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:] // drop the line that was cut
		}
	}
	pos := len(s)
	for n := 0; n <= logKeepLines; n++ {
		i := strings.LastIndexByte(s[:pos], '\n')
		if i < 0 {
			return strings.Clone(s)
		}
		pos = i
	}
	return strings.Clone(s[pos+1:])
}
