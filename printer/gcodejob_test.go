package printer

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	goserial "go.bug.st/serial"
)

func TestParseGCode(t *testing.T) {
	in := "; header\nG28 ; home\n\n  G1 X10 Y10  \n;only comment\nM104 S200\n"
	got, err := ParseGCode(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"G28", "G1 X10 Y10", "M104 S200"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestNumberedLine(t *testing.T) {
	// Checksum from the RepRap wiki's G-code example.
	if got, want := numberedLine(3, "T0"), "N3 T0*57"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseResend(t *testing.T) {
	for _, c := range []struct {
		line string
		n    int
		ok   bool
	}{
		{"Resend: 12", 12, true},
		{"Resend:3", 3, true},
		{"rs N7", 7, true},
		{"ok", 0, false},
		{"Resend: x", 0, false},
	} {
		n, ok := parseResend(c.line)
		if n != c.n || ok != c.ok {
			t.Errorf("%q: got %d %v, want %d %v", c.line, n, ok, c.n, c.ok)
		}
	}
}

// fakePort answers each written line with whatever reply returns.
type fakePort struct {
	mu      sync.Mutex
	readErr error // returned by Read once set
	written []string
	replies chan string
	reply   func(line string) []string
}

func newFakePort(reply func(string) []string) *fakePort {
	return &fakePort{replies: make(chan string, 1024), reply: reply}
}

func (p *fakePort) Write(b []byte) (int, error) {
	line := strings.TrimSpace(string(b))
	p.mu.Lock()
	p.written = append(p.written, line)
	p.mu.Unlock()
	for _, r := range p.reply(line) {
		p.replies <- r + "\n"
	}
	return len(b), nil
}

func (p *fakePort) Read(b []byte) (int, error) {
	p.mu.Lock()
	err := p.readErr
	p.mu.Unlock()
	if err != nil {
		return 0, err
	}
	select {
	case r := <-p.replies:
		return copy(b, r), nil
	case <-time.After(20 * time.Millisecond):
		return 0, nil
	}
}

func (p *fakePort) lines() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.written...)
}

func (p *fakePort) SetMode(*goserial.Mode) error                           { return nil }
func (p *fakePort) Drain() error                                           { return nil }
func (p *fakePort) ResetInputBuffer() error                                { return nil }
func (p *fakePort) ResetOutputBuffer() error                               { return nil }
func (p *fakePort) SetDTR(bool) error                                      { return nil }
func (p *fakePort) SetRTS(bool) error                                      { return nil }
func (p *fakePort) GetModemStatusBits() (*goserial.ModemStatusBits, error) { return nil, nil }
func (p *fakePort) SetReadTimeout(time.Duration) error                     { return nil }
func (p *fakePort) Close() error                                           { return nil }
func (p *fakePort) Break(time.Duration) error                              { return nil }

// connectFake connects a client to p as if the printer had already booted.
func connectFake(t *testing.T, p *fakePort) *Client {
	t.Helper()
	c := NewClient()
	if _, err := c.attach(p, nil, false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Disconnect() })
	return c
}

func TestPrintGCodeStreamsNumberedLines(t *testing.T) {
	p := newFakePort(func(string) []string { return []string{"ok"} })
	c := connectFake(t, p)
	var done []int
	err := c.PrintGCode(context.Background(), []string{"G28", "G1 X1"}, func(d, total int) { done = append(done, d) })
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"M110 N0", numberedLine(1, "G28"), numberedLine(2, "G1 X1"), "M400", "M104 S0", "M140 S0"}
	if got := p.lines(); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
	if !reflect.DeepEqual(done, []int{1, 2}) {
		t.Errorf("progress %v", done)
	}
}

func TestPrintGCodeResends(t *testing.T) {
	failed := false
	p := newFakePort(func(line string) []string {
		if strings.HasPrefix(line, "N2 ") && !failed {
			failed = true
			return []string{"Error:checksum mismatch, Last Line: 1", "Resend: 2", "ok"}
		}
		return []string{"ok"}
	})
	c := connectFake(t, p)
	if err := c.PrintGCode(context.Background(), []string{"G28", "G1 X1", "G1 X2"}, nil); err != nil {
		t.Fatal(err)
	}
	want := []string{"M110 N0", numberedLine(1, "G28"), numberedLine(2, "G1 X1"), numberedLine(2, "G1 X1"), numberedLine(3, "G1 X2"), "M400", "M104 S0", "M140 S0"}
	if got := p.lines(); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

func TestPrintGCodeAbort(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := newFakePort(func(line string) []string {
		if strings.Contains(line, "M109") {
			cancel() // the printer is "heating": no ok
			return []string{"echo:busy: processing"}
		}
		if line == "M108" { // breaks the heat-up wait: M109's ok, then its own
			return []string{"ok", "ok"}
		}
		return []string{"ok"}
	})
	c := connectFake(t, p)
	err := c.PrintGCode(ctx, []string{"G28", "M109 S200", "G1 X1"}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	got := p.lines()
	wantTail := []string{"M108", "M410", "M104 S0", "M140 S0", "M107"}
	if len(got) < len(wantTail) || !reflect.DeepEqual(got[len(got)-len(wantTail):], wantTail) {
		t.Errorf("sent %q, want it to end with %q", got, wantTail)
	}
	for _, l := range got {
		if strings.Contains(l, "G1 X1") {
			t.Errorf("sent %q after abort", l)
		}
	}
	if c.IsPrinting() {
		t.Error("still printing after abort")
	}
}

// Aborting while the last moves finish still stops the printer.
func TestPrintGCodeAbortWhileFinishing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := newFakePort(func(line string) []string {
		switch line {
		case "M400": // moves still running: no ok yet
			cancel()
			return []string{"echo:busy: processing"}
		case "M410": // drops the moves: M400's ok, then its own
			return []string{"ok", "ok"}
		}
		return []string{"ok"}
	})
	c := connectFake(t, p)
	if err := c.PrintGCode(ctx, []string{"G1 X1"}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	want := []string{"M110 N0", numberedLine(1, "G1 X1"), "M400", "M108", "M410", "M104 S0", "M140 S0", "M107"}
	if got := p.lines(); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}
