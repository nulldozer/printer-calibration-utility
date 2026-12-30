package printer

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Geometry describes a UBL mesh grid as reported by the printer: NX x NY
// evenly spaced points spanning [MinX, MaxX] x [MinY, MaxY] (Marlin's
// MESH_MIN_X/Y, MESH_MAX_X/Y and GRID_MAX_POINTS_X/Y). It is read at runtime
// from the `G29 T` report (see MeshReportParser), never hardcoded.
type Geometry struct {
	MinX float64 `json:"min_x"`
	MaxX float64 `json:"max_x"`
	MinY float64 `json:"min_y"`
	MaxY float64 `json:"max_y"`
	NX   int     `json:"nx"`
	NY   int     `json:"ny"`
}

// Valid reports whether g describes a usable grid.
func (g Geometry) Valid() bool {
	return g.NX >= 2 && g.NY >= 2 && g.MaxX > g.MinX && g.MaxY > g.MinY
}

// DistX is the spacing between mesh columns (Marlin's MESH_X_DIST).
func (g Geometry) DistX() float64 { return (g.MaxX - g.MinX) / float64(g.NX-1) }

// DistY is the spacing between mesh rows (Marlin's MESH_Y_DIST).
func (g Geometry) DistY() float64 { return (g.MaxY - g.MinY) / float64(g.NY-1) }

// PointX returns the bed X coordinate of mesh column i (get_mesh_x).
func (g Geometry) PointX(i int) float64 { return g.MinX + float64(i)*g.DistX() }

// PointY returns the bed Y coordinate of mesh row j (get_mesh_y).
func (g Geometry) PointY(j int) float64 { return g.MinY + float64(j)*g.DistY() }

func (g Geometry) String() string {
	return fmt.Sprintf("%dx%d, X %s..%s, Y %s..%s", g.NX, g.NY,
		fmtCoord(g.MinX), fmtCoord(g.MaxX), fmtCoord(g.MinY), fmtCoord(g.MaxY))
}

// Mesh is a UBL mesh. Z is indexed [i][j] like Marlin's z_values[i][j]: i is
// the X index (0 = MESH_MIN_X), j is the Y index (0 = MESH_MIN_Y, the front
// of the bed). Unprobed points are NaN.
//
// Bounded is false when the mesh values were received without a matching
// geometry report; then only NX/NY of Geometry are meaningful.
type Mesh struct {
	Geometry
	Bounded bool
	Z       [][]float64
}

// NewMesh allocates a mesh for g with all points set to NaN.
func NewMesh(g Geometry) *Mesh {
	m := &Mesh{Geometry: g, Bounded: g.Valid()}
	m.Z = make([][]float64, g.NX)
	for i := range m.Z {
		m.Z[i] = make([]float64, g.NY)
		for j := range m.Z[i] {
			m.Z[i][j] = math.NaN()
		}
	}
	return m
}

// IsNaN reports whether point (i, j) is undefined.
func (m *Mesh) IsNaN(i, j int) bool { return math.IsNaN(m.Z[i][j]) }

// NaNPoints returns the (i, j) indexes of all undefined points.
func (m *Mesh) NaNPoints() [][2]int {
	var out [][2]int
	for i := 0; i < m.NX; i++ {
		for j := 0; j < m.NY; j++ {
			if m.IsNaN(i, j) {
				out = append(out, [2]int{i, j})
			}
		}
	}
	return out
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// calcZ0 is Marlin's unified_bed_leveling::calc_z0: linear interpolation (or
// extrapolation) through (a1, z1) and (a2, z2), evaluated at a0.
func calcZ0(a0, a1, z1, a2, z2 float64) float64 {
	return z1 + (z2-z1)*(a0-a1)/(a2-a1)
}

// ZCorrection reproduces unified_bed_leveling::get_z_correction (ubl.h): the
// cell index is clamped to the mesh, so positions outside the mesh are
// linearly extrapolated from the nearest edge cell; within a cell the value
// is bilinear. As in Marlin, a NaN result (any undefined corner) becomes 0.
// (UBL_Z_RAISE_WHEN_OFF_MESH, if a firmware enables it, is not modelled.)
// Requires m.Bounded.
func (m *Mesh) ZCorrection(x, y float64) float64 {
	dx, dy := m.DistX(), m.DistY()
	cx := clampInt(int(math.Floor((x-m.MinX)/dx)), 0, m.NX-2) // cell_index_x
	cy := clampInt(int(math.Floor((y-m.MinY)/dy)), 0, m.NY-2) // cell_index_y
	mx, my := cx+1, cy+1
	x0, x1 := m.PointX(cx), m.PointX(cx+1)
	z1 := calcZ0(x, x0, m.Z[cx][cy], x1, m.Z[mx][cy])
	z2 := calcZ0(x, x0, m.Z[cx][my], x1, m.Z[mx][my])
	z0 := calcZ0(y, m.PointY(cy), z1, m.PointY(cy+1), z2)
	if math.IsNaN(z0) {
		return 0
	}
	return z0
}

// Report headers printed by ubl.cpp display_map: "\nBed Topography Report"
// followed by ":\n" (map type 0, human) or " for CSV:\n" (map type 1).
const (
	MeshReportHeader  = "Bed Topography Report for CSV:"
	HumanReportHeader = "Bed Topography Report:"
)

// ReportEvent is what MeshReportParser.Feed produces when a report ends.
type ReportEvent struct {
	Geometry *Geometry // from a `G29 T` (human) report
	Mesh     *Mesh     // from a `G29 T1` (CSV) report
	Err      error
}

// MeshReportParser assembles `G29 T` and `G29 T1` reports from serial lines
// (Marlin/src/feature/bedlevel/ubl/ubl.cpp, display_map).
//
// `G29 T` (map type 0, human readable) gives the geometry:
//
//	Bed Topography Report:
//	<blank>
//	    ( 20,200)                         (195,200)     <- serial_echo_xy(MESH_MIN_X, MESH_MAX_Y), (MESH_MAX_X, MESH_MAX_Y)
//	        0       1       2       3       4           <- column labels: NX
//	 4 | +0.12   +0.05  [ .    ]  ...                   <- one row per J, back row first: NY
//	   |
//	 ...
//	 0 | ...
//	        0       1       2       3       4
//	    ( 20, 20)                         (195, 20)     <- (MESH_MIN_X, MESH_MIN_Y), (MESH_MAX_X, MESH_MIN_Y)
//
// The corner coordinates are passed to serial_echo_xy as int16_t, i.e.
// truncated toward zero to whole millimetres.
//
// `G29 T1` (map type 1) gives the values:
//
//	Bed Topography Report for CSV:
//	<blank>
//	z[0][NY-1] \t ... z[NX-1][NY-1]      <- back row (max Y) first
//	...
//	z[0][0]    \t ... z[NX-1][0]         <- front row last
//	ok
//
// Values use SERIAL_DECIMAL (2 decimals unless SERIAL_FLOAT_PRECISION);
// undefined points print as "NAN". A CSV mesh is given the most recently
// parsed geometry if its point counts match.
type MeshReportParser struct {
	geom *Geometry // last geometry seen

	csv  bool
	rows [][]float64

	human     bool
	xyLines   [][2][2]float64
	labelsN   int
	rowLabels map[int]bool
}

// Reset forgets the remembered geometry and any partial report.
func (p *MeshReportParser) Reset() { *p = MeshReportParser{} }

// Geometry returns the last geometry parsed, if any.
func (p *MeshReportParser) Geometry() *Geometry { return p.geom }

var (
	reXYPair    = regexp.MustCompile(`\(\s*(-?\d+)\s*,\s*(-?\d+)\s*\)`)
	reHumanRow  = regexp.MustCompile(`^\s*(\d+)\s*\|`)
	reLabelLine = regexp.MustCompile(`^\s*\d+(\s+\d+)*\s*$`)
)

// Feed processes one serial line and returns a non-empty event when a
// report has just been completed.
func (p *MeshReportParser) Feed(line string) ReportEvent {
	line = strings.TrimSpace(line)
	switch {
	case strings.Contains(line, MeshReportHeader):
		p.csv, p.human, p.rows = true, false, nil
		return ReportEvent{}
	case strings.Contains(line, HumanReportHeader):
		p.human, p.csv = true, false
		p.xyLines, p.labelsN, p.rowLabels = nil, 0, map[int]bool{}
		return ReportEvent{}
	}
	if p.human {
		return p.feedHuman(line)
	}
	if p.csv {
		return p.feedCSV(line)
	}
	return ReportEvent{}
}

func (p *MeshReportParser) feedHuman(line string) ReportEvent {
	if pairs := reXYPair.FindAllStringSubmatch(line, -1); len(pairs) == 2 {
		var xy [2][2]float64
		for k, m := range pairs {
			x, _ := strconv.Atoi(m[1])
			y, _ := strconv.Atoi(m[2])
			xy[k] = [2]float64{float64(x), float64(y)}
		}
		p.xyLines = append(p.xyLines, xy)
		if len(p.xyLines) == 2 {
			p.human = false
			return p.finishHuman()
		}
		return ReportEvent{}
	}
	if len(p.xyLines) == 1 {
		if m := reHumanRow.FindStringSubmatch(line); m != nil {
			j, _ := strconv.Atoi(m[1])
			p.rowLabels[j] = true
		} else if p.labelsN == 0 && reLabelLine.MatchString(line) {
			p.labelsN = len(strings.Fields(line))
		}
	}
	return ReportEvent{}
}

func (p *MeshReportParser) finishHuman() ReportEvent {
	top, bottom := p.xyLines[0], p.xyLines[1]
	g := Geometry{
		MinX: top[0][0], MaxY: top[0][1],
		MaxX: top[1][0], MinY: bottom[0][1],
		NX: p.labelsN, NY: len(p.rowLabels),
	}
	if !g.Valid() || bottom[0][0] != g.MinX || bottom[1][0] != g.MaxX || bottom[1][1] != g.MinY || top[1][1] != g.MaxY {
		return ReportEvent{Err: fmt.Errorf("unexpected G29 T report (geometry %v)", g)}
	}
	p.geom = &g
	return ReportEvent{Geometry: &g}
}

func (p *MeshReportParser) feedCSV(line string) ReportEvent {
	if row, ok := parseMeshRow(line); ok {
		p.rows = append(p.rows, row)
		return ReportEvent{}
	}
	if len(p.rows) == 0 {
		// Blank line between the header and the first row; anything else
		// (e.g. stray "echo:" chatter) is ignored until data starts.
		return ReportEvent{}
	}
	// First non-data line after the rows (normally "ok") ends the report.
	rows := p.rows
	p.csv = false
	p.rows = nil
	m, err := meshFromRows(rows, p.geom)
	return ReportEvent{Mesh: m, Err: err}
}

// parseMeshRow parses one tab-separated CSV row. Commas and spaces are also
// accepted as separators. "NAN"/"nan" (and empty fields) are undefined.
func parseMeshRow(line string) ([]float64, bool) {
	if line == "" {
		return nil, false
	}
	var fields []string
	sep := ""
	if strings.Contains(line, "\t") {
		sep = "\t"
	} else if strings.Contains(line, ",") {
		sep = ","
	}
	if sep != "" {
		fields = strings.Split(line, sep)
		for i := range fields {
			fields[i] = strings.TrimSpace(fields[i])
		}
	} else {
		fields = strings.Fields(line)
	}
	if len(fields) < 2 {
		return nil, false
	}
	row := make([]float64, len(fields))
	for i, f := range fields {
		if f == "" || strings.EqualFold(f, "nan") {
			row[i] = math.NaN()
			continue
		}
		v, err := strconv.ParseFloat(f, 64)
		if err != nil || math.IsInf(v, 0) {
			return nil, false
		}
		row[i] = v
	}
	return row, true
}

func meshFromRows(rows [][]float64, geom *Geometry) (*Mesh, error) {
	ny := len(rows)
	nx := len(rows[0])
	if ny < 2 || nx < 2 {
		return nil, fmt.Errorf("mesh report too small (%dx%d)", nx, ny)
	}
	for _, r := range rows {
		if len(r) != nx {
			return nil, fmt.Errorf("mesh report has ragged rows")
		}
	}
	g := Geometry{NX: nx, NY: ny}
	if geom != nil && geom.NX == nx && geom.NY == ny {
		g = *geom
	}
	m := NewMesh(g)
	for k, r := range rows {
		j := ny - 1 - k // rows are printed from max Y down to Y index 0
		for i, v := range r {
			m.Z[i][j] = v
		}
	}
	return m, nil
}

// ParseReports feeds a block of text through a fresh parser and returns the
// last geometry and mesh found (convenience for tests and offline use).
func ParseReports(text string) (*Geometry, *Mesh, error) {
	var p MeshReportParser
	var g *Geometry
	var m *Mesh
	for _, line := range strings.Split(text+"\nok\n", "\n") {
		ev := p.Feed(line)
		if ev.Err != nil {
			return g, m, ev.Err
		}
		if ev.Geometry != nil {
			g = ev.Geometry
		}
		if ev.Mesh != nil {
			m = ev.Mesh
		}
	}
	if g == nil && m == nil {
		return nil, nil, fmt.Errorf("no mesh report found")
	}
	return g, m, nil
}

// RequestGeometry asks a UBL printer for the `G29 T` report (geometry only;
// harmless, no motion).
func (c *Client) RequestGeometry() error { return c.SendRaw("G29 T") }

// RequestStoredMesh loads the mesh stored in EEPROM slot 0 (without
// re-probing) and asks the firmware to report its geometry and values.
func (c *Client) RequestStoredMesh() error {
	return c.queue([]string{"M420 L0", "G29 T", "G29 T1"}...)
}
