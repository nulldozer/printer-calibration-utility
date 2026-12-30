package printer

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// ParseGCode returns the commands in a G-code file: comments (";" to end of
// line) and blank lines removed, whitespace trimmed.
func ParseGCode(r io.Reader) ([]string, error) {
	var cmds []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, ';'); i >= 0 {
			line = line[:i]
		}
		if line = strings.TrimSpace(line); line != "" {
			cmds = append(cmds, line)
		}
	}
	return cmds, sc.Err()
}

// numberedLine adds a line number and checksum, so Marlin can detect a
// corrupted line and ask for it again.
func numberedLine(n int, cmd string) string {
	s := fmt.Sprintf("N%d %s", n, cmd)
	cs := byte(0)
	for i := 0; i < len(s); i++ {
		cs ^= s[i]
	}
	return fmt.Sprintf("%s*%d", s, cs)
}

// maxResends limits how often one line may be resent before giving up.
const maxResends = 10

// ErrJobRunning is returned by PrintGCode while another job is streaming.
var ErrJobRunning = errors.New("a print is already running")

// IsPrinting reports whether PrintGCode is streaming a file.
func (c *Client) IsPrinting() bool { return c.printing.Load() }

// PrintGCode streams cmds to the printer one at a time, each after the
// previous one's "ok", with line numbers and checksums. progress is called
// after each acknowledged command with the number done so far. It blocks
// until the job finishes, fails or ctx is cancelled, so call it on its own
// goroutine. After the last command it waits for the moves to finish and
// turns both heaters off. On cancellation it stops sending and aborts (see abortPrint).
// If the connection ends or the printer restarts, the print fails and is
// never continued on a later connection.
func (c *Client) PrintGCode(ctx context.Context, cmds []string, progress func(done, total int)) error {
	if !c.printing.CompareAndSwap(false, true) {
		return ErrJobRunning
	}
	defer c.printing.Store(false)
	l, err := c.currentLink()
	if err != nil {
		return err
	}

	c.broadcastLog(fmt.Sprintf("Print started: %d commands\n", len(cmds)))
	start := time.Now()
	// The print is one queue job: other queued commands wait until it ends,
	// except those that are safe between its lines (see printSafeCommand).
	done := make(chan error, 1)
	l.q.push(&job{run: func(l *link) error { return c.runPrint(ctx, l, cmds, progress) }, done: done})
	err = <-done
	switch {
	case err == nil:
		c.broadcastLog(fmt.Sprintf("Print finished in %s\n", time.Since(start).Round(time.Second)))
	case errors.Is(err, context.Canceled):
		c.broadcastLog("Print aborted\n")
	default:
		c.broadcastLog(fmt.Sprintf("Print failed: %v\n", err))
	}
	return err
}

// runPrint runs on l's queue worker. The print stops when ctx is cancelled
// (then the printer is stopped: abortPrint) or when l ends.
func (c *Client) runPrint(ctx context.Context, l *link, cmds []string, progress func(done, total int)) error {
	if ctx.Err() != nil {
		return context.Canceled // cancelled while queued: nothing sent yet
	}
	pctx, cancel := context.WithCancelCause(l.ctx)
	defer cancel(nil)
	stop := context.AfterFunc(ctx, func() { cancel(context.Canceled) })
	defer stop()

	err := c.streamNumbered(pctx, l, cmds, progress)
	if err == nil {
		err = c.finishPrint(pctx, l)
	}
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil && l.err() == nil:
		if aerr := c.abortPrint(l); aerr != nil {
			return fmt.Errorf("aborted, but stopping the printer failed: %v: %w", aerr, context.Canceled)
		}
		return context.Canceled
	default:
		// Contact may be lost: try to leave the printer safe. Written
		// directly, since the queue may be stuck behind the lost reply.
		if l.err() != nil {
			return err // nothing can be written any more
		}
		if herr := c.writeUrgent(l, heatersOff...); herr != nil {
			return fmt.Errorf("%w (turning the heaters off failed too: %v)", err, herr)
		}
		c.broadcastLog("Heaters turned off\n")
		return &PrintFailedError{Err: err}
	}
}

func (c *Client) streamNumbered(ctx context.Context, l *link, cmds []string, progress func(done, total int)) error {
	// Reset Marlin's line counter so the first line is N1.
	if _, err := c.exchange(ctx, l, "M110 N0"); err != nil {
		return err
	}
	resends := 0
	for i := 0; i < len(cmds); {
		n := i + 1
		if err := c.runDuringPrint(l); err != nil {
			return err
		}
		c.noteSent(cmds[i])
		resend, err := c.exchange(ctx, l, numberedLine(n, cmds[i]))
		if err != nil {
			return fmt.Errorf("line %d (%s): %w", n, cmds[i], err)
		}
		if resend > 0 {
			if resend > n {
				return fmt.Errorf("printer asked for line %d after line %d", resend, n)
			}
			resends++
			if resends > maxResends {
				return fmt.Errorf("line %d (%s): too many resend requests", n, cmds[i])
			}
			i = resend - 1
			continue
		}
		resends = 0
		i++
		if progress != nil {
			progress(i, len(cmds))
		}
	}
	return nil
}

// finishPrint ends a completely sent print. Marlin acknowledges moves when
// they are queued, so M400 waits until they are done; then both heaters are
// turned off, whether or not the file did so.
func (c *Client) finishPrint(ctx context.Context, l *link) error {
	for _, cmd := range []string{"M400", "M104 S0", "M140 S0"} {
		if _, err := c.exchange(ctx, l, cmd); err != nil {
			return fmt.Errorf("finishing the print (%s): %w", cmd, err)
		}
	}
	c.broadcastLog("Heaters turned off\n")
	return nil
}

// heatersOff turns off both heaters and the part fan.
var heatersOff = []string{"M104 S0", "M140 S0", "M107"}

// PrintFailedError is a print that stopped because of err (not a cancel);
// the heaters were turned off.
type PrintFailedError struct{ Err error }

func (e *PrintFailedError) Error() string { return e.Err.Error() + "; heaters turned off" }
func (e *PrintFailedError) Unwrap() error { return e.Err }

// abortPrint stops the printer after a cancelled print: M108 breaks out of a
// heat-up wait and M410 discards queued moves (both handled immediately
// when Marlin has EMERGENCY_PARSER), then heaters and part fan are turned
// off. The head is not moved. Written directly, bypassing the queue; then
// it waits for the replies (see settle).
func (c *Client) abortPrint(l *link) error {
	if err := c.writeUrgent(l, append([]string{"M108", "M410"}, heatersOff...)...); err != nil {
		return err
	}
	c.resetMotion() // the position after a quick stop is not known
	c.settle(l)
	return nil
}
