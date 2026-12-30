package printer

import (
	"regexp"
	"strconv"
	"strings"
)

// LevelingType is the result of asking the firmware which bed leveling
// system it uses. Only LevelingUBL is supported by the app; everything else
// keeps the Bed Leveling tab disabled.
type LevelingType int

const (
	LevelingUnknown      LevelingType = iota // not detected yet / no answer
	LevelingUBL                              // AUTO_BED_LEVELING_UBL (confirmed)
	LevelingNotUBL                           // positively some other system, or none
	LevelingUnrecognised                     // M420 V answered, but without a known marker
)

func (t LevelingType) String() string {
	switch t {
	case LevelingUBL:
		return "Unified Bed Leveling"
	case LevelingNotUBL:
		return "not Unified Bed Leveling"
	case LevelingUnrecognised:
		return "unrecognised"
	}
	return "unknown"
}

// LevelingDetector determines the leveling type from the response to
// `M420 V`, which is read-only on every Marlin leveling type (unlike G29,
// which starts a probe run on bilinear ABL). Arm it right before sending
// M420 V and feed it every line.
//
// Markers (Marlin/src/gcode/bedlevel/M420.cpp, GcodeSuite::M420):
//
//   - UBL (lines 130-135, inside #if AUTO_BED_LEVELING_UBL): display_map()
//     then "Mesh is valid" / "Mesh is invalid" and "Storage slot: N".
//     Also accepted unarmed: "Unified Bed Leveling System v1.01 ..." from
//     unified_bed_leveling::report_state (ubl.cpp:60-63), printed at boot.
//   - Bilinear (line 205): "Bilinear Leveling Grid:" (bbl.cpp:158; only if
//     the grid is valid).
//   - Mesh bed leveling (line 207): "Mesh Bed Level data:".
//   - Planar/3-point (line 201): "Bed Level Correction Matrix:".
//   - No leveling compiled in: `echo:Unknown command: "M420 V"`.
//   - Every leveling type ends with "echo:Bed Leveling ON"/"OFF"
//     (lines 229-231). Reaching it without any of the markers above (e.g.
//     bilinear with an invalid grid, which prints only "Invalid mesh.")
//     means LevelingUnrecognised. The UBL markers are always printed before
//     it.
type LevelingDetector struct {
	armed bool
}

// Arm starts a detection.
func (d *LevelingDetector) Arm() { d.armed = true }

// Armed reports whether a detection is in progress.
func (d *LevelingDetector) Armed() bool { return d.armed }

// Disarm abandons a detection (e.g. on timeout).
func (d *LevelingDetector) Disarm() { d.armed = false }

// Feed returns done=true with the detected type once known.
func (d *LevelingDetector) Feed(line string) (LevelingType, bool) {
	line = strings.TrimSpace(line)
	if strings.Contains(line, "Unified Bed Leveling System") {
		d.armed = false
		return LevelingUBL, true
	}
	if !d.armed {
		return LevelingUnknown, false
	}
	body := strings.TrimSpace(strings.TrimPrefix(line, "echo:"))
	switch {
	case strings.HasPrefix(body, "Mesh is valid"), strings.HasPrefix(body, "Mesh is invalid"),
		strings.HasPrefix(body, "Storage slot:"):
		d.armed = false
		return LevelingUBL, true
	case strings.HasPrefix(body, "Bilinear Leveling Grid"),
		strings.HasPrefix(body, "Mesh Bed Level data"),
		strings.HasPrefix(body, "Bed Level Correction Matrix"):
		d.armed = false
		return LevelingNotUBL, true
	case strings.HasPrefix(body, "Unknown command") && strings.Contains(strings.ToUpper(body), "M420"):
		d.armed = false
		return LevelingNotUBL, true
	case body == "Bed Leveling ON" || body == "Bed Leveling OFF":
		d.armed = false
		return LevelingUnrecognised, true
	}
	return LevelingUnknown, false
}

// SoftLimits are the XY software endstop limits reported by M211.
type SoftLimits struct {
	MinX, MaxX, MinY, MaxY float64
}

// M211 output (gcode/control/M211.cpp, M211_report via print_pos):
//
//	echo:  Min:  X0.00 Y0.00 Z0.00   Max:  X200.00 Y210.00 Z200.00
var reSoftLimits = regexp.MustCompile(`Min:\s*X\s*(-?[\d.]+)\s+Y\s*(-?[\d.]+).*Max:\s*X\s*(-?[\d.]+)\s+Y\s*(-?[\d.]+)`)

// ParseSoftLimits parses an M211 report line.
func ParseSoftLimits(line string) (*SoftLimits, bool) {
	m := reSoftLimits.FindStringSubmatch(line)
	if m == nil {
		return nil, false
	}
	var v [4]float64
	for k := range v {
		f, err := strconv.ParseFloat(m[k+1], 64)
		if err != nil {
			return nil, false
		}
		v[k] = f
	}
	s := &SoftLimits{MinX: v[0], MinY: v[1], MaxX: v[2], MaxY: v[3]}
	if s.MaxX <= s.MinX || s.MaxY <= s.MinY {
		return nil, false
	}
	return s, true
}

// Extents is the bed area (mm) the plot covers.
type Extents struct {
	MinX, MaxX, MinY, MaxY float64
	Approximate            bool // bed size guessed from the mesh bounds
}

// PlotExtents chooses the area to plot. The printer doesn't report its bed
// size, so the software endstop limits (M211) are used when available,
// widened to include the mesh. Otherwise the bed is assumed to start at 0
// (or the mesh minimum, if negative) with the same inset on the far side as
// the mesh has on the near side.
func PlotExtents(g Geometry, soft *SoftLimits) Extents {
	if soft != nil {
		return Extents{
			MinX: minF(soft.MinX, g.MinX), MaxX: maxF(soft.MaxX, g.MaxX),
			MinY: minF(soft.MinY, g.MinY), MaxY: maxF(soft.MaxY, g.MaxY),
		}
	}
	e := Extents{Approximate: true}
	e.MinX = minF(0, g.MinX)
	e.MinY = minF(0, g.MinY)
	e.MaxX = g.MaxX + (g.MinX - e.MinX)
	e.MaxY = g.MaxY + (g.MinY - e.MinY)
	return e
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// RequestLevelingInfo sends the read-only reports used to detect the
// leveling type and mesh geometry (M420 V; on UBL it also prints the G29 T
// style map with the mesh corners) and the software endstop limits (M211,
// for the plot's bed extents; "Unknown command" if not compiled in).
func (c *Client) RequestLevelingInfo() error {
	return c.queue([]string{"M420 V", "M211"}...)
}
