package printer

import (
	"time"
)

// shutdownTimeout bounds Shutdown: a dead port must not keep the program
// from exiting.
const shutdownTimeout = 2 * time.Second

// shutdownCommands are sent before the program exits, whatever the printer
// is doing. M108 breaks out of a heat-up wait and M410 discards queued moves
// (both at once if Marlin has EMERGENCY_PARSER); then heaters and fan go
// off. Together they fit in Marlin's 128 byte receive buffer, so they aren't
// lost if it is busy.
var shutdownCommands = append([]string{"M108", "M410"}, heatersOff...)

// Shutdown makes the printer safe and disconnects, for when the program is
// about to exit. It stops a running print, writes shutdownCommands without
// waiting for replies and closes the port. It is safe to call from any
// goroutine, more than once, and when not connected.
func (c *Client) Shutdown() {
	c.mu.Lock()
	l := c.link
	c.link = nil
	c.mu.Unlock()
	if l == nil {
		return
	}
	// Ends the queue and any print, so nothing is sent after the commands.
	l.cancel(ErrDisconnected)
	done := make(chan struct{})
	go func() {
		defer close(done)
		l.slog.Event("program exiting")
		for _, cmd := range shutdownCommands {
			if _, err := l.port.Write([]byte(cmd + "\n")); err != nil {
				l.slog.Event("write error: " + err.Error())
				break
			}
			l.slog.Sent(cmd)
		}
		_ = l.port.Drain()
		time.Sleep(100 * time.Millisecond) // the USB adapter's own buffer
		l.port.Close()
		l.slog.Close()
	}()
	select {
	case <-done:
	case <-time.After(shutdownTimeout):
	}
}
