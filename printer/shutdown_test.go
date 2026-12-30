package printer

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestShutdownDuringPrint(t *testing.T) {
	p := holdPort(numberedLine(1, "M109 S210")) // still heating
	c := connectFake(t, p)
	res := make(chan error, 1)
	go func() {
		res <- c.PrintGCode(context.Background(), []string{"M109 S210", "G1 X1", "G1 X2"}, nil)
	}()
	eventually(t, "the heat-up", func() bool { return len(p.lines()) == 2 })
	c.Shutdown()
	if err := waitResult(t, res); !errors.Is(err, ErrDisconnected) {
		t.Errorf("print ended with %v", err)
	}
	c.Shutdown() // again: nothing more
	time.Sleep(50 * time.Millisecond)
	want := []string{"M110 N0", numberedLine(1, "M109 S210"), "M108", "M410", "M104 S0", "M140 S0", "M107"}
	if got := p.lines(); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

func TestShutdownIdleAndDisconnected(t *testing.T) {
	NewClient().Shutdown() // not connected: no-op
	p := holdPort()
	c := connectFake(t, p)
	c.Shutdown()
	if got := p.lines(); !reflect.DeepEqual(got, shutdownCommands) {
		t.Errorf("sent %q, want %q", got, shutdownCommands)
	}
}

// stuckPort never finishes writing.
type stuckPort struct{ *fakePort }

func (stuckPort) Write([]byte) (int, error) { select {} }

func TestShutdownDoesNotHang(t *testing.T) {
	c := NewClient()
	if _, err := c.attach(stuckPort{holdPort()}, nil, false); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	c.Shutdown()
	if d := time.Since(start); d > shutdownTimeout+time.Second {
		t.Errorf("took %s", d)
	}
}
