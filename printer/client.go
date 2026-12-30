package printer

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	goserial "go.bug.st/serial"
)

type Client struct {
	mu             sync.Mutex
	link           *link // the open connection; see ack.go
	logListeners   []func(string)
	tempListeners  []func(hCurrent, hTarget, bCurrent, bTarget, hPower, bPower string)
	bedListeners   []func(string)
	monitoring     bool
	hotTarget      float64
	motion         motionState   // see motion.go
	ackTimeout     time.Duration // 0: ackIdleTimeout (tests shorten it)
	longAckTimeout time.Duration // 0: longAckIdleTimeout
	bootTimeout    time.Duration // 0: bootTimeout
	settleTimeout  time.Duration // 0: settleIdleTimeout
	printing       atomic.Bool   // see gcodejob.go
}

func NewClient() *Client {
	return &Client{}
}

func (c *Client) AddLogListener(f func(string)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.logListeners = append(c.logListeners, f)
}

// AddTempListener registers f for temperature reports. hPower and bPower are
// the heater PWM values (0..127) from "@:" and "B@:", or "" when absent.
func (c *Client) AddTempListener(f func(hCurrent, hTarget, bCurrent, bTarget, hPower, bPower string)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tempListeners = append(c.tempListeners, f)
}

func (c *Client) AddBedLevelListener(f func(string)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bedListeners = append(c.bedListeners, f)
}

func (c *Client) AddHotTargetListener(f func(float64)) {
	// Deprecated; left as no-op to avoid breaking callers.
}

// ClearLineBuffer drops any partially buffered serial data.
func (c *Client) ClearLineBuffer() {
	c.mu.Lock()
	l := c.link
	c.mu.Unlock()
	if l != nil {
		l.mu.Lock()
		l.lineBuf = ""
		l.mu.Unlock()
	}
}

// IsConnected reports whether a port is open (it may have failed since; see
// Send).
func (c *Client) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.link != nil
}

func (c *Client) MonitoringActive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.monitoring
}

func (c *Client) HotendTarget() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hotTarget
}

func (c *Client) Connect(portName string, baud int) error {
	mode := &goserial.Mode{BaudRate: baud}
	port, err := goserial.Open(portName, mode)
	if err != nil {
		return err
	}
	if err := port.SetReadTimeout(500 * time.Millisecond); err != nil {
		port.Close()
		return err
	}

	if c.IsConnected() {
		port.Close()
		return fmt.Errorf("already connected")
	}
	slog, path, err := openSessionLog(portName, baud)
	if err != nil {
		c.broadcastLog(fmt.Sprintf("Session log disabled: %v\n", err))
	} else {
		c.broadcastLog(fmt.Sprintf("Logging session to %s\n", path))
	}

	c.resetMotion() // connecting resets the board
	if _, err := c.attach(port, slog, true); err != nil {
		slog.Close()
		port.Close()
		return err
	}
	return nil
}

// Disconnect closes the connection. A running print or command fails with
// ErrDisconnected, and so does everything queued.
func (c *Client) Disconnect() error {
	c.mu.Lock()
	l := c.link
	c.link = nil
	c.mu.Unlock()
	if l == nil {
		return nil
	}
	l.cancel(ErrDisconnected)
	c.resetMotion()
	err := l.port.Close()
	l.slog.Close()
	return err
}

// SendRaw queues one command (see Send) without waiting for it. It only
// fails when not connected.
func (c *Client) SendRaw(cmd string) error { return c.queue(cmd) }

// Operations
func (c *Client) ResetZOffset() error {
	// G90: G0 Z0 must go to Z=0 even if the printer was left in relative
	// mode. Waits until the printer has finished (homing takes a while).
	return <-c.Send("M851 Z0", "G28", "G90", "G0 Z0")
}

func (c *Client) MoveToZ(z float64) error {
	// G90: z is a position; in relative mode the steps would add up.
	return c.queue("G90", fmt.Sprintf("G0 Z%.3f", z))
}

func (c *Client) ApplyZOffset(z float64) error {
	return c.SendRaw(fmt.Sprintf("M851 Z%.3f", z))
}

func (c *Client) SaveSettings() error {
	return c.SendRaw("M500")
}

func (c *Client) StartTempMonitoring() error {
	c.monitoring = true
	return c.SendRaw("M155 S1")
}

func (c *Client) StopTempMonitoring() error {
	c.monitoring = false
	return c.SendRaw("M155 S0")
}

func (c *Client) PreheatHotend(temp float64) error {
	return c.SendRaw(fmt.Sprintf("M104 S%.0f", temp))
}

func (c *Client) PreheatBed(temp float64) error {
	return c.SendRaw(fmt.Sprintf("M140 S%.0f", temp))
}

// RunBedLevelingRoutine probes, fills, saves and activates the mesh. It
// blocks until the printer has acknowledged the last command, so call it on
// its own goroutine.
func (c *Client) RunBedLevelingRoutine() error {
	cmds := []string{
		"M501",
		"M851",
		"G28",
		"G29 P1",
		"G29 T",  // geometry (corners, point counts)
		"G29 T1", // snapshot: points still NAN here are the ones P3 fills in
		"G29 P3",
		"G29 S0",
		"M500", // persist storage slot 0 so the mesh is loaded at boot
		"G29 L0",
		"M420 S1",
		"G29 T",  // geometry
		"G29 T1", // report the final mesh for the plot
	}
	return <-c.Send(cmds...)
}

func (c *Client) PrintValidationPattern() error {
	cmds := []string{
		HomeIfNeeded,          // G26 refuses to run unless homed; skip if already homed
		"M420 L0",             // load the stored mesh (in-memory mesh is zeroed at boot otherwise)
		"G26 H220 P0.5 L0.15", // G26 enables leveling itself
	}
	return c.queue(cmds...)
}

// internal
func (c *Client) readLoop(l *link) {
	buf := make([]byte, 1024)
	reHot := regexp.MustCompile(`T:([0-9.]+)\s*/\s*([0-9.]+)`)
	reBed := regexp.MustCompile(`B:([0-9.]+)\s*/\s*([0-9.]+)`)
	for l.ctx.Err() == nil {
		n, err := l.port.Read(buf)
		if l.ctx.Err() != nil {
			return // closed by Disconnect
		}
		if err != nil {
			if isTimeoutError(err) {
				continue
			}
			// The USB device is gone ("device not configured"): fail
			// whatever is running instead of letting it wait.
			l.cancel(fmt.Errorf("connection lost: %w", err))
			l.slog.Event(fmt.Sprintf("read error: %v", err))
			c.broadcastLog(fmt.Sprintf("Read error: %v. Disconnect and reconnect.\n", err))
			return
		}
		if n == 0 {
			continue
		}
		data := string(buf[:n])
		c.broadcastLog(data)
		c.consumeDataLines(l, data, reHot, reBed)
	}
}

func (c *Client) broadcastLog(text string) {
	c.mu.Lock()
	listeners := append([]func(string){}, c.logListeners...)
	c.mu.Unlock()
	for _, f := range listeners {
		f(text)
	}
}

func (c *Client) broadcastTemp(hCurrent, hTarget, bCurrent, bTarget, hPower, bPower string) {
	c.mu.Lock()
	listeners := append([]func(string, string, string, string, string, string){}, c.tempListeners...)
	c.mu.Unlock()
	for _, f := range listeners {
		f(hCurrent, hTarget, bCurrent, bTarget, hPower, bPower)
	}
}

func (c *Client) consumeDataLines(l *link, chunk string, reHot, reBed *regexp.Regexp) {
	l.mu.Lock()
	l.lineBuf += chunk
	lines := strings.Split(l.lineBuf, "\n")
	l.lineBuf = lines[len(lines)-1]
	l.mu.Unlock()
	complete := lines[:len(lines)-1]

	for _, line := range complete {
		l.slog.Received(line)
		c.noteAckLine(l, line)
		c.consumeTempLine(line, reHot, reBed)
		c.consumeBedLine(line)
	}
}

func (c *Client) consumeTempLine(line string, reHot, reBed *regexp.Regexp) {
	if !c.monitoring {
		return
	}
	var hcur, htar, bcur, btar string
	if m := reHot.FindStringSubmatch(line); len(m) == 3 {
		hcur, htar = m[1], m[2]
	}
	if m := reBed.FindStringSubmatch(line); len(m) == 3 {
		bcur, btar = m[1], m[2]
	}
	if hcur != "" || bcur != "" {
		hpow, bpow := parseHeaterPower(line)
		c.broadcastTemp(hcur, htar, bcur, btar, hpow, bpow)
	}
}

var (
	reHotPower = regexp.MustCompile(`(?:^|\s)@:([0-9]+)`)
	reBedPower = regexp.MustCompile(`B@:([0-9]+)`)
)

// parseHeaterPower returns the hotend ("@:") and bed ("B@:") PWM values in
// a temperature report, or "" for each that is missing.
func parseHeaterPower(line string) (hot, bed string) {
	if m := reHotPower.FindStringSubmatch(line); m != nil {
		hot = m[1]
	}
	if m := reBedPower.FindStringSubmatch(line); m != nil {
		bed = m[1]
	}
	return hot, bed
}

func (c *Client) consumeBedLine(line string) {
	c.mu.Lock()
	listeners := append([]func(string){}, c.bedListeners...)
	c.mu.Unlock()
	if len(listeners) == 0 {
		return
	}
	for _, f := range listeners {
		f(line)
	}
}

func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	type timeout interface{ Timeout() bool }
	if t, ok := err.(timeout); ok && t.Timeout() {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "timeout")
}
