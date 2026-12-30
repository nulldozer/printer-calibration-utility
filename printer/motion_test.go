package printer

import (
	"reflect"
	"testing"
	"time"
)

func TestChangesLeveling(t *testing.T) {
	cases := map[string]bool{
		"G28":           true,
		"G28 O":         true,
		"g28 X":         true,
		"N12 G28*55":    true,
		"G29 P1":        true,
		"G26 H220":      true,
		"M420 S1":       true,
		"M501":          true,
		"M112":          true,
		"G0 X10":        false,
		"G91":           false,
		"M84":           false,
		"M104 S200":     false,
		"M851 Z-1":      false,
		"; comment":     false,
		"M500 ; G28 no": false,
	}
	for cmd, want := range cases {
		if got := changesLeveling(cmd); got != want {
			t.Errorf("changesLeveling(%q) = %v, want %v", cmd, got, want)
		}
	}
}

func TestJogCommands(t *testing.T) {
	// Leveling state unknown: home-if-needed, apply leveling, full move.
	got := jogCommands(levelingUnknown, 20, 65, 0, true)
	want := []string{"G28 O", "M420 L0 S1", "G90", "G0 Z2 F480", "G0 X20 Y65 F3000", "G0 Z0 F480"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("unknown = %q", got)
	}
	// Leveling already on: no M420.
	got = jogCommands(levelingOn, 63.75, 65, 1, true)
	want = []string{"G28 O", "G90", "G0 Z2 F480", "G0 X63.75 Y65 F3000", "G0 Z1 F480"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("on = %q", got)
	}
	// Leveling on but must be turned off.
	got = jogCommands(levelingOn, 195, 200, 1, false)
	want = []string{"G28 O", "M420 S0", "G90", "G0 Z2 F480", "G0 X195 Y200 F3000", "G0 Z1 F480"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("off = %q", got)
	}
}

func TestNoteSentTracksLeveling(t *testing.T) {
	c := NewClient()
	c.motion.leveling = levelingOn
	c.noteSent("M104 S200")
	c.noteSent("G1 X5")
	if c.motion.leveling != levelingOn {
		t.Error("moves/temps must not invalidate leveling")
	}
	c.noteSent("M420 L0")
	if c.motion.leveling != levelingUnknown {
		t.Error("M420 should invalidate leveling")
	}
	c.motion.leveling = levelingOff
	c.resetMotion()
	if c.motion.leveling != levelingUnknown {
		t.Error("reset")
	}
}

func TestMovesHead(t *testing.T) {
	cases := map[string]bool{
		"G0 Z0.1": true, "G1 X5": true, "G28 O": true, "M421 I1 J2 Z0.1": true,
		"M84": true, "M114": false, "M105": false, "M155 S1": false, "G29 S0": true,
	}
	for cmd, want := range cases {
		if got := movesHead(cmd); got != want {
			t.Errorf("movesHead(%q) = %v, want %v", cmd, got, want)
		}
	}
	c := NewClient()
	g := c.MotionGen()
	c.noteSent("M114")
	if c.MotionGen() != g {
		t.Error("M114 must not change the motion generation")
	}
	c.noteSent("G0 Z1")
	if c.MotionGen() == g {
		t.Error("G0 must change the motion generation")
	}
}

func TestMeshPointCommands(t *testing.T) {
	got := meshPointCommands(1, 4, -0.0625, true, 0)
	want := []string{"M421 I1 J4 Z-0.0625", "G29 S0", "G90", "G0 Z0 F480", "M114"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
	if got := meshPointCommands(0, 0, 0.1, false, 0); len(got) != 2 {
		t.Errorf("no move: %q", got)
	}
}

// The mesh editor records MotionGen right after queueing its own move and
// compares later, so writing the queued commands must not change it.
func TestQueuedMoveKeepsMotionGen(t *testing.T) {
	p := holdPort(HomeIfNeeded) // homing: the rest is written much later
	c := connectFake(t, p)
	if err := c.JogToMeshPoint(104.5, 152.5, 1, true); err != nil {
		t.Fatal(err)
	}
	_ = c.RequestPosition()
	g := c.MotionGen()
	eventually(t, "G28 O", func() bool { return len(p.lines()) == 1 })
	p.replies <- "ok\n"
	if err := waitResult(t, c.Send("M115")); err != nil {
		t.Fatal(err)
	}
	if c.MotionGen() != g {
		t.Fatal("our own queued move counted as someone else's")
	}

	// -/+ must work after the move, and leave the state valid too.
	if err := c.MoveNozzleZ(0.95); err != nil {
		t.Fatal(err)
	}
	g = c.MotionGen()
	if err := waitResult(t, c.Send("M115")); err != nil {
		t.Fatal(err)
	}
	if c.MotionGen() != g {
		t.Fatal("our own Z step counted as someone else's")
	}

	// Leveling is known to be on, so a second jog doesn't reload the mesh.
	c.motion.mu.Lock()
	lev := c.motion.leveling
	c.motion.mu.Unlock()
	if lev != levelingOn {
		t.Errorf("leveling state %v after the jog, want on", lev)
	}

	// Another tab's move does count.
	if err := waitResult(t, c.Send("G91", "G1 X10 F3000", "G90")); err != nil {
		t.Fatal(err)
	}
	if c.MotionGen() == g {
		t.Error("another move wasn't noticed")
	}
}

func TestFailedMoveChangesMotionGen(t *testing.T) {
	p := holdPort("G0 Z0.95 F480")
	c := connectFake(t, p)
	c.ackTimeout = 100 * time.Millisecond
	if err := c.MoveNozzleZ(0.95); err != nil {
		t.Fatal(err)
	}
	g := c.MotionGen()
	eventually(t, "the failed move to be noticed", func() bool { return c.MotionGen() != g })
}

func TestPrintChangesMotionGen(t *testing.T) {
	c := connectFake(t, holdPort())
	g := c.MotionGen()
	if err := c.PrintGCode(t.Context(), []string{"G1 X5"}, nil); err != nil {
		t.Fatal(err)
	}
	if c.MotionGen() == g {
		t.Error("the print's move wasn't noticed")
	}
}
