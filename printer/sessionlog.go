package printer

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// sessionLog writes every line sent to and received from the printer to a
// file, each prefixed with a local timestamp, so temperature curves, heater
// power (@:, B@:), commands and errors can be lined up afterwards.
//
// Line format:
//
//	2026-11-24T22:10:01.123 > G28        command sent
//	2026-11-24T22:10:01.456 < ok T:...   line received
//	2026-11-24T22:10:02.000 # ...        event (connect, disconnect, read error)
type sessionLog struct {
	mu        sync.Mutex
	f         *os.File
	w         *bufio.Writer
	lastEvent string
	repeats   int
}

const sessionLogTimeFormat = "2006-01-02T15:04:05.000"

// SessionLogDir is where session logs go: $PCU_LOG_DIR if set, otherwise
// ~/printer-calibration-logs.
func SessionLogDir() string {
	if d := os.Getenv("PCU_LOG_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "printer-calibration-logs"
	}
	return filepath.Join(home, "printer-calibration-logs")
}

func openSessionLog(portName string, baud int) (*sessionLog, string, error) {
	dir := SessionLogDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", err
	}
	path := filepath.Join(dir, "session-"+time.Now().Format("20060102-150405")+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, "", err
	}
	l := &sessionLog{f: f, w: bufio.NewWriter(f)}
	l.Event(fmt.Sprintf("connected to %s @ %d baud", portName, baud))
	return l, path, nil
}

func (l *sessionLog) Sent(cmd string)      { l.write('>', cmd) }
func (l *sessionLog) Received(line string) { l.write('<', line) }

// Event logs a non-serial event. Identical consecutive events (such as a read
// error repeating every 200 ms after the USB device vanishes) are collapsed.
func (l *sessionLog) Event(text string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if text == l.lastEvent {
		l.repeats++
		l.mu.Unlock()
		return
	}
	l.mu.Unlock()
	l.flushRepeats()
	l.mu.Lock()
	l.lastEvent = text
	l.mu.Unlock()
	l.write('#', text)
}

func (l *sessionLog) flushRepeats() {
	l.mu.Lock()
	n := l.repeats
	l.repeats = 0
	l.mu.Unlock()
	if n > 0 {
		l.writeRaw('#', fmt.Sprintf("(previous event repeated %d more times)", n))
	}
}

func (l *sessionLog) write(dir byte, text string) {
	if l == nil {
		return
	}
	if dir != '#' {
		l.flushRepeats()
		l.mu.Lock()
		l.lastEvent = ""
		l.mu.Unlock()
	}
	l.writeRaw(dir, text)
}

func (l *sessionLog) writeRaw(dir byte, text string) {
	text = strings.TrimRight(text, "\r\n")
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.w == nil {
		return
	}
	fmt.Fprintf(l.w, "%s %c %s\n", time.Now().Format(sessionLogTimeFormat), dir, text)
	// Flush every line: the point is to have the lines right before a crash
	// or disconnect, and the data rate is tiny.
	l.w.Flush()
}

func (l *sessionLog) Close() {
	if l == nil {
		return
	}
	l.flushRepeats()
	l.writeRaw('#', "disconnected")
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.w != nil {
		l.w.Flush()
		l.f.Close()
		l.w = nil
	}
}
