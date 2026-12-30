package printer

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// waitResult waits for a Send result.
func waitResult(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("no result")
		return nil
	}
}

// eventually polls cond until it holds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// holdPort answers "ok" except to lines in held, which get no reply until
// the test pushes one.
func holdPort(held ...string) *fakePort {
	return newFakePort(func(line string) []string {
		for _, h := range held {
			if line == h {
				return nil
			}
		}
		return []string{"ok"}
	})
}

func TestSendWaitsForOkAndKeepsOrder(t *testing.T) {
	p := holdPort("G1 X10 F3000")
	c := connectFake(t, p)
	first := c.Send("G91", "G1 X10 F3000", "G90")
	second := c.Send("G91", "G1 X10 F3000", "G90")

	eventually(t, "the first move", func() bool { return len(p.lines()) == 2 })
	time.Sleep(50 * time.Millisecond)
	if got := p.lines(); len(got) != 2 {
		t.Fatalf("sent %q before the move's ok", got)
	}
	for i := 0; i < 2; i++ {
		eventually(t, "the next move", func() bool { return len(p.lines()) == 2+3*i })
		p.replies <- "ok\n"
	}
	if err := waitResult(t, first); err != nil {
		t.Fatal(err)
	}
	if err := waitResult(t, second); err != nil {
		t.Fatal(err)
	}
	want := []string{"G91", "G1 X10 F3000", "G90", "G91", "G1 X10 F3000", "G90"}
	if got := p.lines(); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

func TestTimeoutDropsQueuedAndResyncs(t *testing.T) {
	p := holdPort("G1 X1") // its ok is lost
	c := connectFake(t, p)
	c.ackTimeout = 100 * time.Millisecond
	first := c.Send("G1 X1")
	second := c.Send("G1 X2")
	third := c.Send("G1 X3")

	var nr *NoResponseError
	if err := waitResult(t, first); !errors.As(err, &nr) {
		t.Fatalf("first: got %v, want NoResponseError", err)
	}
	for _, ch := range []<-chan error{second, third} {
		if err := waitResult(t, ch); !errors.Is(err, ErrDropped) {
			t.Fatalf("got %v, want ErrDropped", err)
		}
	}
	// M400's ok doesn't settle the lost one, so the resync gives up too and
	// the queue carries on.
	if err := waitResult(t, c.Send("G1 X4")); err != nil {
		t.Fatalf("after resync: %v", err)
	}
	want := []string{"G1 X1", "M400", "G1 X4"}
	if got := p.lines(); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

func TestLateOkAbsorbedByResync(t *testing.T) {
	p := holdPort("G1 X1", "M400")
	c := connectFake(t, p)
	c.ackTimeout = 100 * time.Millisecond
	var nr *NoResponseError
	if err := waitResult(t, c.Send("G1 X1")); !errors.As(err, &nr) {
		t.Fatalf("got %v, want NoResponseError", err)
	}
	eventually(t, "M400", func() bool { return len(p.lines()) == 2 })
	p.replies <- "ok\n" // G1 X1's, late
	next := c.Send("G1 X2")
	time.Sleep(30 * time.Millisecond)
	if got := p.lines(); len(got) != 2 {
		t.Fatalf("sent %q before M400's ok", got)
	}
	p.replies <- "ok\n" // M400's
	if err := waitResult(t, next); err != nil {
		t.Fatal(err)
	}
}

func TestAutoReportsDontKeepCommandAlive(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)
	p := holdPort("G28")
	c := connectFake(t, p)
	c.longAckTimeout = 150 * time.Millisecond
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				p.replies <- " T:25.05 /0.00 B:20.62 /0.00 @:0 B@:0\n"
			}
		}
	}()
	var nr *NoResponseError
	if err := waitResult(t, c.Send("G28")); !errors.As(err, &nr) {
		t.Fatalf("got %v, want NoResponseError", err)
	}
}

func TestBusyAndHeatingReportsKeepCommandAlive(t *testing.T) {
	p := holdPort("G28")
	c := connectFake(t, p)
	c.longAckTimeout = 100 * time.Millisecond
	res := c.Send("G28")
	for i := 0; i < 10; i++ {
		time.Sleep(40 * time.Millisecond)
		if i%2 == 0 {
			p.replies <- "echo:busy: processing\n"
		} else {
			p.replies <- " T:200.1 /210.0 B:60.0 /60.0 @:127 B@:0 W:?\n"
		}
	}
	p.replies <- "ok\n"
	if err := waitResult(t, res); err != nil {
		t.Fatal(err)
	}
}

func TestEmergencyCommandSkipsQueueAndItsOkIsCounted(t *testing.T) {
	p := holdPort("G1 X10")
	c := connectFake(t, p)
	move := c.Send("G1 X10")
	next := c.Send("G1 X20")
	eventually(t, "the move", func() bool { return len(p.lines()) == 1 })
	if err := waitResult(t, c.Send("M410")); err != nil { // replied to at once
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if got := p.lines(); !reflect.DeepEqual(got, []string{"G1 X10", "M410"}) {
		t.Fatalf("sent %q; M410's ok must not count as the move's", got)
	}
	p.replies <- "ok\n"
	if err := waitResult(t, move); err != nil {
		t.Fatal(err)
	}
	if err := waitResult(t, next); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyPrintSafeCommandsDuringPrint(t *testing.T) {
	p := holdPort(numberedLine(1, "G1 X1"))
	c := connectFake(t, p)
	printDone := make(chan error, 1)
	go func() { printDone <- c.PrintGCode(t.Context(), []string{"G1 X1", "G1 X2"}, nil) }()
	eventually(t, "the first print line", func() bool { return len(p.lines()) == 2 })

	if err := waitResult(t, c.Send("G91", "G1 X10", "G90")); !errors.Is(err, ErrJobRunning) {
		t.Fatalf("jog during print: got %v, want ErrJobRunning", err)
	}
	temp := c.Send("M104 S200")
	p.replies <- "ok\n"
	if err := waitResult(t, temp); err != nil {
		t.Fatal(err)
	}
	if err := <-printDone; err != nil {
		t.Fatal(err)
	}
	want := []string{"M110 N0", numberedLine(1, "G1 X1"), "M104 S200", numberedLine(2, "G1 X2"), "M400", "M104 S0", "M140 S0"}
	if got := p.lines(); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

func TestIsAutoReport(t *testing.T) {
	for line, want := range map[string]bool{
		"T:25.05 /50.00 B:20.62 /0.00 @:68 B@:0":  true,
		"T:200.1 /210.0 B:60.0 /60.0 @:127 W:?":   false,
		"ok T:25.05 /50.00 B:20.62 /0.00 @:68":    false,
		"echo:busy: processing":                   false,
		strings.TrimSpace(" T:25.0 /0.0 B:20 /0"): true,
	} {
		if got := isAutoReport(line); got != want {
			t.Errorf("%q: got %v, want %v", line, got, want)
		}
	}
}

func TestDisconnectStopsPrintAndNothingLeaksIntoNextConnection(t *testing.T) {
	old := holdPort(numberedLine(1, "G28")) // homing: no ok yet
	c := NewClient()
	if _, err := c.attach(old, nil, false); err != nil {
		t.Fatal(err)
	}
	printDone := make(chan error, 1)
	go func() {
		printDone <- c.PrintGCode(context.Background(), []string{"G28", "G1 Z5 F5000", "M190 S60"}, nil)
	}()
	eventually(t, "the first print line", func() bool { return len(old.lines()) == 2 })
	queued := c.Send("M104 S0") // print-safe: queued behind the print line

	if err := c.Disconnect(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-printDone:
		if !errors.Is(err, ErrDisconnected) {
			t.Fatalf("print: got %v, want ErrDisconnected", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("print still running after disconnect")
	}
	if err := waitResult(t, queued); !errors.Is(err, ErrDisconnected) {
		t.Fatalf("queued command: got %v, want ErrDisconnected", err)
	}

	fresh := holdPort()
	if _, err := c.attach(fresh, nil, false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Disconnect() })
	if err := waitResult(t, c.Send("M155 S1")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if got := fresh.lines(); !reflect.DeepEqual(got, []string{"M155 S1"}) {
		t.Errorf("new connection got %q, want only M155 S1", got)
	}
	if got := old.lines(); len(got) != 2 {
		t.Errorf("old connection got %q after disconnect", got)
	}
}

func TestReadErrorFailsRunningCommand(t *testing.T) {
	p := holdPort("G28")
	c := connectFake(t, p)
	res := c.Send("G28")
	eventually(t, "G28", func() bool { return len(p.lines()) == 1 })
	p.mu.Lock()
	p.readErr = errors.New("device not configured")
	p.mu.Unlock()
	if err := waitResult(t, res); err == nil || !strings.Contains(err.Error(), "device not configured") {
		t.Fatalf("got %v, want the read error", err)
	}
	if err := waitResult(t, c.Send("G1 X1")); err == nil {
		t.Fatal("Send succeeded on a failed connection")
	}
}

func TestWaitsForBootBeforeWriting(t *testing.T) {
	p := holdPort()
	c := NewClient()
	if _, err := c.attach(p, nil, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Disconnect() })
	res := c.Send("M155 S1")
	abort := c.Send("M108") // emergency, but nobody is listening yet either
	time.Sleep(100 * time.Millisecond)
	if got := p.lines(); len(got) != 0 {
		t.Fatalf("sent %q before the printer started", got)
	}
	p.replies <- " T:219.99 /220.00 B:start\n" // the board reset mid-report
	if err := waitResult(t, res); err != nil {
		t.Fatal(err)
	}
	if err := waitResult(t, abort); err != nil {
		t.Fatal(err)
	}
	if got := p.lines(); !reflect.DeepEqual(got, []string{"M155 S1", "M108"}) {
		t.Errorf("sent %q", got)
	}
}

func TestBootWaitGivesUpForBoardsThatDontReset(t *testing.T) {
	p := holdPort()
	c := NewClient()
	c.bootTimeout = 100 * time.Millisecond
	if _, err := c.attach(p, nil, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Disconnect() })
	if err := waitResult(t, c.Send("M115")); err != nil {
		t.Fatal(err)
	}
}

func TestPrinterRestartFailsRunningAndQueued(t *testing.T) {
	p := holdPort("G28")
	c := connectFake(t, p)
	running := c.Send("G28")
	queued := c.Send("G1 X10")
	eventually(t, "G28", func() bool { return len(p.lines()) == 1 })
	p.replies <- "start\n"
	for _, ch := range []<-chan error{running, queued} {
		if err := waitResult(t, ch); !errors.Is(err, ErrPrinterRestarted) {
			t.Fatalf("got %v, want ErrPrinterRestarted", err)
		}
	}
	if err := waitResult(t, c.Send("M115")); err != nil {
		t.Fatalf("after restart: %v", err)
	}
	if got := p.lines(); !reflect.DeepEqual(got, []string{"G28", "M115"}) {
		t.Errorf("sent %q", got)
	}
}

func TestAbortWithLostOkDoesntStallNextCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	line1 := numberedLine(1, "G1 X87.743 Y121.257 E2.8921")
	p := newFakePort(func(line string) []string {
		if line == line1 {
			cancel() // its ok is swallowed by the quick stop
			return nil
		}
		return []string{"ok"}
	})
	c := connectFake(t, p)
	c.settleTimeout = 150 * time.Millisecond
	c.ackTimeout = 2 * time.Second
	err := c.PrintGCode(ctx, []string{"G1 X87.743 Y121.257 E2.8921"}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	start := time.Now()
	if err := waitResult(t, c.Send("M18 X Y")); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("M18 took %s", d)
	}
}

func TestIsStartLine(t *testing.T) {
	for line, want := range map[string]bool{
		"start":                         true,
		"   start":                      true,
		" T:219.99 /220.00 B:start":     true,
		"\x00\xffstart":                 true,
		"echo:Print start":              false,
		"restart":                       false,
		"echo:busy: processing":         false,
		"//action:notification Restart": false,
	} {
		if got := isStartLine(line); got != want {
			t.Errorf("%q: got %v, want %v", line, got, want)
		}
	}
}
