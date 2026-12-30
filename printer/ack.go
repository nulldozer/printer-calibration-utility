package printer

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	goserial "go.bug.st/serial"
)

// Command queue
//
// Every command goes through one FIFO queue per connection and is written
// only after the previous command's "ok". Writing back-to-back overflowed
// Marlin's serial buffer once its planner was full, and the overflow was
// silently discarded (seen 2026-11-18: everything after G29 P3 in the
// leveling routine vanished while G29 P1 probed).
//
// Replies are matched by counting: owed is the number of lines written whose
// "ok" hasn't arrived, and a command is acknowledged when owed reaches 0.
// Lines written outside the queue (emergency commands, abort) count too, so
// their "ok"s can't be mistaken for a queued command's.
//
// A command times out when the printer sends nothing that shows it is still
// working on it for the idle timeout. Temperature auto-reports (M155) arrive
// every second regardless, so they don't count. After a timeout the queued
// commands are dropped (a move arriving long after the click is worse than
// none) and the queue resynchronises with M400 before going on.
//
// Everything belongs to one connection (link): its queue, its worker, its
// reply count. When the connection ends, its running job is stopped and its
// queued jobs fail; nothing can carry over to the next connection. (Before
// 2026-12-09 a print whose USB link dropped kept running and resumed on the
// next connection.)
//
// Connecting resets most boards, and lines written before the firmware has
// started are lost. The worker waits for Marlin's "start" line (or
// bootTimeout, for boards that don't reset) before writing anything. A
// "start" later on means the printer restarted: the replies owed will never
// come, so the running job fails and the queued ones are dropped.

const (
	// ackIdleTimeout is how long a command may go without any sign of
	// progress. Marlin sends "echo:busy: processing" every couple of seconds
	// while a long command runs (HOST_KEEPALIVE_FEATURE).
	ackIdleTimeout = 30 * time.Second
	// longAckIdleTimeout is for commands that may legitimately run silently
	// for minutes on a printer built without HOST_KEEPALIVE_FEATURE.
	longAckIdleTimeout = 10 * time.Minute
	// bootTimeout is how long to wait for "start" after connecting. Marlin
	// prints it about 0.9 s after the port is opened (Mega 2560 bootloader).
	bootTimeout = 5 * time.Second
	// settleIdleTimeout bounds the wait for the replies to an abort. A quick
	// stop (M410) can swallow the "ok" of the line in flight.
	settleIdleTimeout = 5 * time.Second
)

// ErrDropped is the result of a queued command that was dropped because an
// earlier one got no response.
var ErrDropped = errors.New("dropped: an earlier command got no response")

// ErrDisconnected is the result of commands still queued or running when
// the connection was closed.
var ErrDisconnected = errors.New("disconnected")

// ErrPrinterRestarted is the result of commands queued or running when the
// printer restarted (it printed "start" again).
var ErrPrinterRestarted = errors.New("the printer restarted")

var errNotConnected = errors.New("not connected")

// NoResponseError is returned when a command's "ok" doesn't arrive.
type NoResponseError struct {
	Cmd  string
	Idle time.Duration
}

func (e *NoResponseError) Error() string {
	return fmt.Sprintf("no response to %q for %s", e.Cmd, e.Idle)
}

// link is one connection to the printer.
type link struct {
	port      goserial.Port
	slog      *sessionLog // nil if the session log couldn't be opened
	ctx       context.Context
	cancel    context.CancelCauseFunc // with ErrDisconnected or the I/O error
	q         cmdQueue
	booted    chan struct{} // closed once the firmware has started
	bootOnce  sync.Once
	ackNotify chan struct{} // cap 1: a line arrived

	mu           sync.Mutex
	owed         int
	resend       int
	restarts     int // "start" lines after boot
	lastActivity time.Time
	lineBuf      string
}

func newLink(port goserial.Port, slog *sessionLog) *link {
	ctx, cancel := context.WithCancelCause(context.Background())
	return &link{
		port:      port,
		slog:      slog,
		ctx:       ctx,
		cancel:    cancel,
		q:         cmdQueue{wake: make(chan struct{}, 1)},
		booted:    make(chan struct{}),
		ackNotify: make(chan struct{}, 1),
	}
}

// err is why the link ended, or nil while it is up.
func (l *link) err() error {
	if l.ctx.Err() == nil {
		return nil
	}
	return context.Cause(l.ctx)
}

func (l *link) markBooted() (first bool) {
	l.bootOnce.Do(func() {
		close(l.booted)
		first = true
	})
	return first
}

func (l *link) isBooted() bool {
	select {
	case <-l.booted:
		return true
	default:
		return false
	}
}

func (l *link) notify() {
	select {
	case l.ackNotify <- struct{}{}:
	default:
	}
}

// job is one unit of the queue: no other queued command is written between
// its commands.
type job struct {
	cmds []string
	// run, instead of cmds, runs on the queue worker (a print).
	run func(l *link) error
	// duringPrint jobs may run between the lines of a print; others wait
	// until it finishes.
	duringPrint bool
	done        chan error // buffered 1
}

type cmdQueue struct {
	mu     sync.Mutex
	jobs   []*job
	closed error         // set when the link has ended: new jobs fail at once
	wake   chan struct{} // cap 1
}

func (q *cmdQueue) push(j *job) {
	q.mu.Lock()
	if q.closed != nil {
		q.mu.Unlock()
		j.done <- q.closed
		return
	}
	q.jobs = append(q.jobs, j)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// pop returns the next job, waiting for one; nil once stop is closed.
func (q *cmdQueue) pop(stop <-chan struct{}) *job {
	for {
		select {
		case <-stop:
			return nil
		default:
		}
		q.mu.Lock()
		if len(q.jobs) > 0 {
			j := q.jobs[0]
			q.jobs = q.jobs[1:]
			q.mu.Unlock()
			return j
		}
		q.mu.Unlock()
		select {
		case <-q.wake:
		case <-stop:
			return nil
		}
	}
}

// takeDuringPrint removes and returns the queued jobs that may run during a
// print, in order.
func (q *cmdQueue) takeDuringPrint() []*job {
	q.mu.Lock()
	defer q.mu.Unlock()
	var take, keep []*job
	for _, j := range q.jobs {
		if j.duringPrint {
			take = append(take, j)
		} else {
			keep = append(keep, j)
		}
	}
	q.jobs = keep
	return take
}

// dropAll fails every queued job with err and returns how many there were.
func (q *cmdQueue) dropAll(err error) int {
	q.mu.Lock()
	jobs := q.jobs
	q.jobs = nil
	q.mu.Unlock()
	for _, j := range jobs {
		j.done <- err
	}
	return len(jobs)
}

// close fails the queued jobs and every job pushed from now on with err.
func (q *cmdQueue) close(err error) {
	q.mu.Lock()
	q.closed = err
	q.mu.Unlock()
	q.dropAll(err)
}

// emergencyCommand reports whether cmd is handled by Marlin's
// EMERGENCY_PARSER as soon as it is received, so it is written at once
// instead of waiting behind queued commands.
func emergencyCommand(cmd string) bool {
	switch gcodeWord(cmd) {
	case "M108", "M112", "M410", "M876":
		return true
	}
	return false
}

// longCommand reports whether cmd may run for minutes.
func longCommand(cmd string) bool {
	switch gcodeWord(cmd) {
	case "G26", "G28", "G29", "G33", "G34", "G35", "G76", "M0", "M1", "M48",
		"M109", "M190", "M191", "M303", "M400", "M600":
		return true
	}
	return false
}

// printSafeCommand reports whether cmd may be sent between a print's lines:
// it neither moves the head nor changes modes the print relies on.
func printSafeCommand(cmd string) bool {
	switch gcodeWord(cmd) {
	case "M104", "M105", "M106", "M107", "M114", "M115", "M140", "M155", "M220", "M221":
		return true
	}
	return false
}

// currentLink returns the open connection, or an error if there is none or
// it has failed.
func (c *Client) currentLink() (*link, error) {
	c.mu.Lock()
	l := c.link
	c.mu.Unlock()
	if l == nil {
		return nil, errNotConnected
	}
	if err := l.err(); err != nil {
		return nil, err
	}
	return l, nil
}

// Send queues cmds to be written in order, each after the previous one's
// "ok", with no other queued command in between. It returns at once; the
// channel then receives nil when the last command was acknowledged, or the
// error that stopped the sequence. A single emergency command (M108, M112,
// M410, M876) is written immediately instead. While a print runs, only
// commands that are safe between its lines are accepted (ErrJobRunning).
func (c *Client) Send(cmds ...string) <-chan error {
	done := make(chan error, 1)
	var clean []string
	for _, cmd := range cmds {
		if cmd = strings.TrimSpace(cmd); cmd != "" {
			clean = append(clean, cmd)
		}
	}
	if len(clean) == 0 {
		done <- nil
		return done
	}
	l, err := c.currentLink()
	if err != nil {
		done <- err
		return done
	}
	if len(clean) == 1 && emergencyCommand(clean[0]) && l.isBooted() {
		c.noteSent(clean[0])
		done <- c.writeLine(l, clean[0])
		return done
	}
	safe := true
	for _, cmd := range clean {
		safe = safe && printSafeCommand(cmd)
	}
	if !safe && c.IsPrinting() {
		// It would wait for the whole print; running it afterwards would
		// surprise more than refusing it now.
		done <- ErrJobRunning
		return done
	}
	// Noted now rather than when written: callers read MotionGen right after
	// queueing their own move to recognise later moves by others.
	for _, cmd := range clean {
		c.noteSent(cmd)
	}
	l.q.push(&job{cmds: clean, duringPrint: safe, done: done})
	return done
}

// queue is Send for callers that don't wait for the result: it only reports
// an immediate failure (not connected).
func (c *Client) queue(cmds ...string) error {
	select {
	case err := <-c.Send(cmds...):
		return err
	default:
		return nil
	}
}

// writeUrgent writes cmds at once, bypassing the queue.
func (c *Client) writeUrgent(l *link, cmds ...string) error {
	for _, cmd := range cmds {
		if err := c.writeLine(l, cmd); err != nil {
			return err
		}
	}
	return nil
}

// settle waits for the replies still owed after writeUrgent. If they stop
// coming, the missing ones are taken as lost, so the next command isn't
// stuck waiting for them.
func (c *Client) settle(l *link) {
	l.mu.Lock()
	restarts := l.restarts
	l.mu.Unlock()
	c.mu.Lock()
	idle := c.settleTimeout
	c.mu.Unlock()
	if idle <= 0 {
		idle = settleIdleTimeout
	}
	_, err := c.waitReplies(l.ctx, l, "the abort commands", idle, restarts)
	var nr *NoResponseError
	if errors.As(err, &nr) {
		l.mu.Lock()
		n := l.owed
		l.owed = 0
		l.mu.Unlock()
		c.event(l, fmt.Sprintf("%d reply(s) to the abort commands never came; assuming they were lost", n))
	}
}

// attach makes port the current connection and starts its reader and queue
// worker. With waitBoot the worker waits for the firmware to start first.
func (c *Client) attach(port goserial.Port, slog *sessionLog, waitBoot bool) (*link, error) {
	l := newLink(port, slog)
	if !waitBoot {
		l.markBooted()
	}
	c.mu.Lock()
	if c.link != nil {
		c.mu.Unlock()
		return nil, fmt.Errorf("already connected")
	}
	c.link = l
	c.mu.Unlock()
	go c.readLoop(l)
	go c.runQueue(l)
	return l, nil
}

func (c *Client) runQueue(l *link) {
	defer func() { l.q.close(l.err()) }()

	t := time.NewTimer(c.bootWait())
	select {
	case <-l.booted:
	case <-t.C:
		if l.markBooted() {
			c.event(l, fmt.Sprintf("no \"start\" from the printer within %s; assuming it didn't restart", c.bootWait()))
		}
	case <-l.ctx.Done():
		t.Stop()
		return
	}
	t.Stop()

	for {
		j := l.q.pop(l.ctx.Done())
		if j == nil {
			return
		}
		err := c.runJob(l, j)
		j.done <- err
		var nr *NoResponseError
		if errors.As(err, &nr) {
			c.recoverFromTimeout(l, err)
		}
	}
}

func (c *Client) runJob(l *link, j *job) error {
	if j.run != nil {
		return j.run(l)
	}
	for _, cmd := range j.cmds {
		if _, err := c.exchange(l.ctx, l, cmd); err != nil {
			c.resetMotion() // noted when queued, but not (all) carried out
			return err
		}
	}
	return nil
}

// runDuringPrint runs the queued jobs that may go between a print's lines.
func (c *Client) runDuringPrint(l *link) error {
	for _, j := range l.q.takeDuringPrint() {
		err := c.runJob(l, j)
		j.done <- err
		if err != nil {
			return err
		}
	}
	return nil
}

// recoverFromTimeout drops the queued commands and waits for the printer to
// catch up: M400's "ok" comes after the replies still owed, late or not. If
// that doesn't arrive either, the missing replies are taken as lost.
func (c *Client) recoverFromTimeout(l *link, cause error) {
	n := l.q.dropAll(ErrDropped)
	c.resetMotion() // the dropped commands were noted when queued
	c.event(l, fmt.Sprintf("%v; dropped %d queued command group(s), resyncing with M400", cause, n))
	if _, err := c.exchangeIdle(l.ctx, l, "M400", c.timeout(false)); err != nil && l.err() == nil {
		l.mu.Lock()
		l.owed = 0
		l.mu.Unlock()
		c.event(l, fmt.Sprintf("resync failed (%v); assuming the missing replies were lost", err))
	}
}

// event writes text to the session log and the serial console.
func (c *Client) event(l *link, text string) {
	l.slog.Event(text)
	c.broadcastLog(text + "\n")
}

func (c *Client) timeout(long bool) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if long {
		if c.longAckTimeout > 0 {
			return c.longAckTimeout
		}
		return longAckIdleTimeout
	}
	if c.ackTimeout > 0 {
		return c.ackTimeout
	}
	return ackIdleTimeout
}

func (c *Client) bootWait() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bootTimeout > 0 {
		return c.bootTimeout
	}
	return bootTimeout
}

// exchange writes cmd and waits until every reply owed, including cmd's, has
// arrived. If Marlin asked for a line again ("Resend: N", after a checksum or
// line number error) meanwhile, it returns N; otherwise 0. It fails with
// context.Cause(ctx) if ctx ends first.
func (c *Client) exchange(ctx context.Context, l *link, cmd string) (resend int, err error) {
	return c.exchangeIdle(ctx, l, cmd, c.timeout(longCommand(cmd)))
}

// exchangeIdle is exchange with an explicit idle timeout.
func (c *Client) exchangeIdle(ctx context.Context, l *link, cmd string, idle time.Duration) (int, error) {
	l.mu.Lock()
	l.resend = 0
	restarts := l.restarts
	l.mu.Unlock()
	if err := c.writeLine(l, cmd); err != nil {
		return 0, err
	}
	return c.waitReplies(ctx, l, cmd, idle, restarts)
}

// waitReplies waits until no reply is owed. restarts is l.restarts from
// before the commands were written.
func (c *Client) waitReplies(ctx context.Context, l *link, cmd string, idle time.Duration, restarts int) (int, error) {
	for {
		l.mu.Lock()
		owed, resend, last, r := l.owed, l.resend, l.lastActivity, l.restarts
		l.mu.Unlock()
		if r != restarts {
			return 0, ErrPrinterRestarted
		}
		if owed == 0 {
			return resend, nil
		}
		if err := l.err(); err != nil {
			return 0, err
		}
		wait := time.Until(last.Add(idle))
		if wait <= 0 {
			return 0, &NoResponseError{Cmd: cmd, Idle: idle}
		}
		t := time.NewTimer(wait)
		select {
		case <-l.ackNotify:
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return 0, context.Cause(ctx)
		}
		t.Stop()
	}
}

// writeLine writes one line over l and counts the reply it owes. A write
// error ends the link.
func (c *Client) writeLine(l *link, cmd string) error {
	if err := l.err(); err != nil {
		return err
	}
	l.mu.Lock()
	l.owed++
	l.lastActivity = time.Now()
	l.mu.Unlock()
	if _, err := l.port.Write([]byte(cmd + "\n")); err != nil {
		l.mu.Lock()
		l.owed--
		l.mu.Unlock()
		lost := fmt.Errorf("connection lost: %w", err)
		l.cancel(lost)
		c.event(l, fmt.Sprintf("write error sending %q: %v", cmd, err))
		return lost
	}
	l.slog.Sent(cmd)
	return nil
}

// noteAckLine accounts for a received line. Called on l's reader goroutine.
func (c *Client) noteAckLine(l *link, line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if isStartLine(line) {
		c.notePrinterStart(l)
		return
	}
	l.mu.Lock()
	switch {
	case isOK(line):
		if l.owed > 0 { // an "ok" nothing is waiting for (after a resync) is ignored
			l.owed--
		}
		l.lastActivity = time.Now()
	case isAutoReport(line):
		// Not a sign that the current command is progressing.
	default:
		if n, ok := parseResend(line); ok {
			l.resend = n
		}
		l.lastActivity = time.Now()
	}
	l.mu.Unlock()
	l.notify()
}

// notePrinterStart handles Marlin's "start": the end of the boot wait after
// connecting, or else a restart (reset button, watchdog, kill), after which
// the replies owed will never come.
func (c *Client) notePrinterStart(l *link) {
	if l.markBooted() {
		l.slog.Event("printer started")
		return
	}
	l.mu.Lock()
	l.owed = 0
	l.restarts++
	l.lastActivity = time.Now()
	l.mu.Unlock()
	n := l.q.dropAll(ErrPrinterRestarted)
	c.resetMotion()
	c.event(l, fmt.Sprintf("the printer restarted; stopped the running command and dropped %d queued command group(s)", n))
	l.notify()
}

// isStartLine recognises the "start" Marlin prints when it boots. It may
// follow noise or the unfinished line that was being sent when the board
// reset (" T:219.99 /220.00 B:start").
func isStartLine(line string) bool {
	t := strings.TrimFunc(line, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) })
	if t == "start" {
		return true
	}
	if !strings.HasSuffix(t, "start") {
		return false
	}
	// Not part of a word: "restart" or "Print start" are messages.
	prev := t[len(t)-len("start")-1]
	return prev != ' ' && !('a' <= prev && prev <= 'z' || 'A' <= prev && prev <= 'Z' || '0' <= prev && prev <= '9')
}

func isOK(line string) bool { return line == "ok" || strings.HasPrefix(line, "ok ") }

// isAutoReport recognises M155 temperature auto-reports (" T:25.05 /50.00
// B:..."). The reports printed while M109/M190 wait carry a "W:" countdown
// and do count as progress: some printers send nothing else while heating.
func isAutoReport(line string) bool {
	return strings.HasPrefix(line, "T:") && !strings.Contains(line, "W:")
}

// parseResend recognises Marlin's "Resend: 12" (also "rs 12" / "rs N12").
func parseResend(line string) (int, bool) {
	var rest string
	switch {
	case strings.HasPrefix(line, "Resend:"):
		rest = line[len("Resend:"):]
	case strings.HasPrefix(line, "rs "):
		rest = line[len("rs "):]
	default:
		return 0, false
	}
	rest = strings.TrimPrefix(strings.TrimSpace(rest), "N")
	n, err := strconv.Atoi(strings.TrimSpace(rest))
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}
