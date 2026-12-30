package main

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/nulldozer/printer-calibration-utility/printer"
)

// shutdownOnSignal turns the printer off when the program is told to end
// (Ctrl-C, kill, terminal closed). It doesn't need the UI thread, so it also
// works when the window hangs. A force quit (SIGKILL) can't be caught.
func shutdownOnSignal(client *printer.Client) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-ch
		client.Shutdown()
		os.Exit(1)
	}()
}
