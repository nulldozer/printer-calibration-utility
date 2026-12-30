package printer

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Feedrates for jogging to mesh points (mm/min). Firmware limits
// (Configuration.h DEFAULT_MAX_FEEDRATE): X/Y 500 mm/s, Z 13 mm/s.
const (
	JogFeedXY = 3000 // 50 mm/s
	JogFeedZ  = 480  // 8 mm/s
	// JogSafeZ is the height the nozzle is lifted to before an XY move.
	JogSafeZ = 2.0
)

// HomeIfNeeded homes only when the firmware says it's required: Marlin's
// "G28 O" returns immediately if all axes are already homed (G28.cpp,
// axes_should_home). With HOME_AFTER_DEACTIVATE enabled in the firmware this
// also rehomes after the steppers were switched off by the idle timeout.
const HomeIfNeeded = "G28 O"

type levelingState int

const (
	levelingUnknown levelingState = iota
	levelingOn
	levelingOff
)

// motionState tracks whether this app knows that mesh leveling is on or off,
// so a jog only sends M420 when needed. Homing is left to the firmware
// (HomeIfNeeded), and the head position is not tracked: every jog lifts and
// moves, since a G28 O may or may not have moved the head.
type motionState struct {
	mu       sync.Mutex
	leveling levelingState
	// gen is incremented whenever a command that may move the head or
	// change how the mesh is applied is queued (see movesHead), so the mesh
	// editor can tell whether the nozzle is still where it put it.
	gen atomic.Int64
}

func (c *Client) resetMotion() {
	c.motion.gen.Add(1)
	c.motion.mu.Lock()
	c.motion.leveling = levelingUnknown
	c.motion.mu.Unlock()
}

// gcodeWord returns the normalised command word of a G-code line ("G28" for
// "N12 g028 X*55"), or "" for a blank/comment line.
func gcodeWord(cmd string) string {
	if i := strings.IndexAny(cmd, ";*"); i >= 0 { // comment / checksum
		cmd = cmd[:i]
	}
	fields := strings.Fields(strings.ToUpper(cmd))
	if len(fields) > 0 && strings.HasPrefix(fields[0], "N") { // line number
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return ""
	}
	code := fields[0]
	// Normalise "G028" to "G28" etc.
	if len(code) > 1 {
		if n, err := strconv.Atoi(code[1:]); err == nil {
			code = code[:1] + strconv.Itoa(n)
		}
	}
	return code
}

// changesLeveling reports whether a G-code line may enable, disable or reload
// mesh leveling (so the tracked state must be forgotten).
func changesLeveling(cmd string) bool {
	switch gcodeWord(cmd) {
	case "G28", "G26", "G29", "G33", "M1004", "M420", "M501", "M502", "M112", "M999":
		return true
	}
	return false
}

// movesHead reports whether a G-code line may move the head, change the
// coordinate system or change the Z correction under the nozzle.
func movesHead(cmd string) bool {
	if changesLeveling(cmd) {
		return true
	}
	switch gcodeWord(cmd) {
	case "G0", "G1", "G2", "G3", "G5", "G34", "G35", "G80", "G91", "G92",
		"M18", "M84", "M206", "M421", "M428", "M851":
		return true
	}
	return false
}

// noteSent updates the tracked state when cmd is queued (or, for a print's
// lines, written). If it then fails or is dropped, resetMotion forgets it.
func (c *Client) noteSent(cmd string) {
	if movesHead(cmd) {
		c.motion.gen.Add(1)
	}
	if !changesLeveling(cmd) {
		return
	}
	c.motion.mu.Lock()
	c.motion.leveling = levelingUnknown
	c.motion.mu.Unlock()
}

func fmtCoord(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func levelingCommand(apply bool) string {
	if apply {
		return "M420 L0 S1" // load stored mesh (slot 0) and enable leveling
	}
	return "M420 S0"
}

// jogCommands returns the commands to move the nozzle to (x, y, z): home if
// the firmware needs it, set leveling if its state isn't known to match, then
// lift to JogSafeZ, move in XY and lower to z.
func jogCommands(lev levelingState, x, y, z float64, applyMesh bool) []string {
	cmds := []string{HomeIfNeeded}
	want := levelingOff
	if applyMesh {
		want = levelingOn
	}
	if lev != want {
		cmds = append(cmds, levelingCommand(applyMesh))
	}
	return append(cmds,
		"G90",
		fmt.Sprintf("G0 Z%s F%d", fmtCoord(JogSafeZ), JogFeedZ),
		fmt.Sprintf("G0 X%s Y%s F%d", fmtCoord(x), fmtCoord(y), JogFeedXY),
		fmt.Sprintf("G0 Z%s F%d", fmtCoord(z), JogFeedZ),
	)
}

// JogToMeshPoint moves the nozzle to absolute (x, y, z), homing first if the
// firmware requires it, applying (or removing) mesh leveling as requested,
// and lifting to JogSafeZ before the XY move.
//
// The commands are queued as one group (see Send). It is meant to be called
// from the UI thread.
func (c *Client) JogToMeshPoint(x, y, z float64, applyMesh bool) error {
	c.motion.mu.Lock()
	cmds := jogCommands(c.motion.leveling, x, y, z, applyMesh)
	c.motion.mu.Unlock()

	if err := c.queue(cmds...); err != nil {
		return err
	}

	// G28 O (when it does home) restores the prior leveling state
	// (RESTORE_LEVELING_AFTER_G28), so the state set above still holds.
	c.motion.mu.Lock()
	if applyMesh {
		c.motion.leveling = levelingOn
	} else {
		c.motion.leveling = levelingOff
	}
	c.motion.mu.Unlock()
	return nil
}

// MotionGen returns a counter that changes whenever a command that may move
// the head (or change the mesh correction under it) is queued, or one fails,
// or the connection changes. Callers record it right after their own moves.
func (c *Client) MotionGen() int64 { return c.motion.gen.Load() }

// RequestPosition asks for the current position (M114).
func (c *Client) RequestPosition() error { return c.SendRaw("M114") }

// MoveNozzleZ moves the nozzle to absolute Z (logical, i.e. with mesh
// leveling applied when it is on) without moving X/Y, then asks for the
// position.
func (c *Client) MoveNozzleZ(z float64) error {
	return c.queue([]string{"G90", fmt.Sprintf("G0 Z%s F%d", fmtCoord(z), JogFeedZ), "M114"}...)
}

// meshPointCommands sets UBL mesh point (i, j) to z (M421), saves the mesh to
// EEPROM slot 0 (G29 S0) and, if moveZ is set, moves the nozzle to logical
// Z=moveZTo.
//
// G29 S0 rewrites the slot, but Marlin's AVR EEPROM driver only writes bytes
// whose value changed (PersistentStore::write_data) and mesh slots carry no
// CRC, so only the changed point's bytes are worn.
func meshPointCommands(i, j int, z float64, moveZ bool, moveZTo float64) []string {
	cmds := []string{fmt.Sprintf("M421 I%d J%d Z%.4f", i, j, z), "G29 S0"}
	if moveZ {
		cmds = append(cmds, "G90", fmt.Sprintf("G0 Z%s F%d", fmtCoord(moveZTo), JogFeedZ), "M114")
	}
	return cmds
}

// SetMeshPoint sets mesh point (i, j) to z and saves the mesh to slot 0. With
// moveZ, the nozzle is then moved to logical Z=moveZTo (see meshPointCommands).
func (c *Client) SetMeshPoint(i, j int, z float64, moveZ bool, moveZTo float64) error {
	return c.queue(meshPointCommands(i, j, z, moveZ, moveZTo)...)
}
