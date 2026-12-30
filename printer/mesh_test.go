package printer

import (
	"math"
	"path/filepath"
	"testing"
)

// Output of `G29 T1` as produced by ubl.cpp display_map(1) (CRLF line ends,
// 2-decimal SERIAL_DECIMAL, NAN for unprobed points, back row first).
const sampleReport = "\r\nBed Topography Report for CSV:\r\n\r\n" +
	"0.40\t0.41\t0.42\t0.43\tNAN\r\n" +
	"0.30\t0.31\t0.32\t0.33\t0.34\r\n" +
	"0.20\t0.21\t0.22\t0.23\t0.24\r\n" +
	"0.10\t0.11\t0.12\t0.13\t0.14\r\n" +
	"-0.05\t0.01\t0.02\t0.03\t0.04\r\n" +
	"ok\r\n"

// Output of `G29 T` (map type 0) for a 5x5 mesh 20..195 x 20..200, built
// exactly as ubl.cpp display_map / serial_echo_xy / serial_echo_column_labels
// print it (eachsp = 8, twixt = 8*5 - 18 = 22). [ ] marks the nozzle's
// nearest point, "  .   " an undefined one.
const sampleHuman = "\r\nBed Topography Report:\r\n\r\n" +
	"    ( 20,200)                      (195,200)\r\n" +
	"        0       1       2       3       4      \r\n" +
	" 4 | +0.40   +0.41   +0.42   +0.43     .    \r\n" +
	"   |\r\n" +
	" 3 | +0.30   +0.31   +0.32   +0.33   +0.34  \r\n" +
	"   |\r\n" +
	" 2 | +0.20   +0.21   +0.22   +0.23   +0.24  \r\n" +
	"   |\r\n" +
	" 1 | +0.10   +0.11   +0.12   +0.13   +0.14  \r\n" +
	"   |\r\n" +
	" 0 |[-0.05]  +0.01   +0.02   +0.03   +0.04  \r\n" +
	"        0       1       2       3       4      \r\n" +
	"    ( 20, 20)                      (195, 20)\r\n" +
	"\r\n" +
	"ok\r\n"

var sampleGeometry = Geometry{MinX: 20, MaxX: 195, MinY: 20, MaxY: 200, NX: 5, NY: 5}

func feedAll(t *testing.T, p *MeshReportParser, text string) (geoms []Geometry, meshes []*Mesh) {
	t.Helper()
	line := ""
	for _, r := range text {
		if r == '\n' {
			ev := p.Feed(line)
			if ev.Err != nil {
				t.Fatalf("Feed: %v", ev.Err)
			}
			if ev.Geometry != nil {
				geoms = append(geoms, *ev.Geometry)
			}
			if ev.Mesh != nil {
				meshes = append(meshes, ev.Mesh)
			}
			line = ""
			continue
		}
		line += string(r)
	}
	return
}

func TestParseMeshReportOrientation(t *testing.T) {
	var p MeshReportParser
	_, ms := feedAll(t, &p, "echo:busy: processing\nT:200.0 /200.0 B:60.0 /60.0\n"+sampleReport+"0.1\t0.2\n")
	if len(ms) != 1 {
		t.Fatalf("got %d meshes, want 1", len(ms))
	}
	m := ms[0]
	if m.NX != 5 || m.NY != 5 {
		t.Fatalf("size %dx%d", m.NX, m.NY)
	}
	if m.Bounded {
		t.Error("mesh without a G29 T report must not be Bounded")
	}
	// Last printed row is j=0 (front), first value is i=0 (left).
	if m.Z[0][0] != -0.05 || m.Z[4][0] != 0.04 {
		t.Errorf("front row wrong: %v %v", m.Z[0][0], m.Z[4][0])
	}
	if m.Z[0][4] != 0.40 || m.Z[1][3] != 0.31 {
		t.Errorf("back rows wrong: %v %v", m.Z[0][4], m.Z[1][3])
	}
	if !m.IsNaN(4, 4) {
		t.Errorf("back-right should be NaN, got %v", m.Z[4][4])
	}
	if got := m.NaNPoints(); len(got) != 1 || got[0] != [2]int{4, 4} {
		t.Errorf("NaNPoints = %v", got)
	}
}

func TestParseHumanGeometry(t *testing.T) {
	var p MeshReportParser
	gs, ms := feedAll(t, &p, sampleHuman)
	if len(ms) != 0 {
		t.Fatal("human map must not produce a mesh")
	}
	if len(gs) != 1 || gs[0] != sampleGeometry {
		t.Fatalf("geometry = %+v", gs)
	}
	// The following CSV report picks up the geometry.
	_, ms = feedAll(t, &p, sampleReport)
	if len(ms) != 1 || !ms[0].Bounded || ms[0].Geometry != sampleGeometry {
		t.Fatalf("mesh geometry = %+v", ms)
	}
	// A CSV mesh of a different size does not.
	_, ms = feedAll(t, &p, "Bed Topography Report for CSV:\n\n1\t2\t3\n4\t5\t6\n7\t8\t9\nok\n")
	if len(ms) != 1 || ms[0].Bounded {
		t.Fatalf("3x3 mesh must not be Bounded: %+v", ms)
	}
	p.Reset()
	if p.Geometry() != nil {
		t.Error("Reset must forget geometry")
	}
}

func TestParseHumanGeometryOtherPrinter(t *testing.T) {
	// 3x4 grid, negative and two-digit coordinates, single-digit padding.
	text := "Bed Topography Report:\n\n" +
		"    ( -5,215)              (  5,215)\n" +
		"        0       1       2      \n" +
		" 3 | +0.10   +0.20   +0.30  \n   |\n" +
		" 2 | +0.10   +0.20   +0.30  \n   |\n" +
		" 1 | +0.10   +0.20   +0.30  \n   |\n" +
		" 0 | +0.10   +0.20   +0.30  \n" +
		"        0       1       2      \n" +
		"    ( -5, 15)              (  5, 15)\n"
	g, _, err := ParseReports(text)
	if err != nil {
		t.Fatal(err)
	}
	want := Geometry{MinX: -5, MaxX: 5, MinY: 15, MaxY: 215, NX: 3, NY: 4}
	if *g != want {
		t.Errorf("geometry = %+v", *g)
	}
	if !near(g.DistX(), 5) || !near(g.DistY(), 200.0/3) || !near(g.PointY(3), 215) {
		t.Errorf("spacing %v %v", g.DistX(), g.DistY())
	}
}

func TestParseHumanGeometryMalformed(t *testing.T) {
	var p MeshReportParser
	var gotErr bool
	for _, l := range []string{"Bed Topography Report:", "    ( 20,200)   (195,200)", " 0 | +0.1", "    ( 20, 20)   (195, 20)"} {
		if ev := p.Feed(l); ev.Err != nil {
			gotErr = true
		}
	}
	if !gotErr {
		t.Error("1x1 grid should be rejected")
	}
}

func TestParseMeshReportVariants(t *testing.T) {
	// 3x3, lowercase nan, empty field, comma separators.
	_, m, err := ParseReports("Bed Topography Report for CSV:\n\n1,nan,3\n4,,6\n7,8,9")
	if err != nil {
		t.Fatal(err)
	}
	if m.NX != 3 || m.NY != 3 || m.Z[0][0] != 7 || !m.IsNaN(1, 2) || !m.IsNaN(1, 1) || m.Z[2][2] != 3 {
		t.Errorf("unexpected mesh %+v", m.Z)
	}
	if _, _, err := ParseReports("Bed Topography Report for CSV:\n1\t2\t3\n4\t5\n"); err == nil {
		t.Error("ragged rows should fail")
	}
	if _, _, err := ParseReports("no report here"); err == nil {
		t.Error("missing report should fail")
	}
}

func TestParserIgnoresStrayLines(t *testing.T) {
	var p MeshReportParser
	gs, ms := feedAll(t, &p, "ok\n0.1\t0.2\n( 20,200) (195,200)\n 4 | +0.10 +0.20\nok\n")
	if len(gs) != 0 || len(ms) != 0 {
		t.Fatalf("stray lines produced %v %v", gs, ms)
	}
}

func meshFrom(f func(x, y float64) float64) *Mesh {
	m := NewMesh(sampleGeometry)
	for i := 0; i < m.NX; i++ {
		for j := 0; j < m.NY; j++ {
			m.Z[i][j] = f(m.PointX(i), m.PointY(j))
		}
	}
	return m
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestGeometry(t *testing.T) {
	m := NewMesh(sampleGeometry)
	if m.PointX(0) != 20 || m.PointX(4) != 195 || m.PointY(0) != 20 || m.PointY(4) != 200 {
		t.Fatal("mesh bounds")
	}
	if !near(m.DistX(), 43.75) || !near(m.DistY(), 45) {
		t.Fatalf("dist %v %v", m.DistX(), m.DistY())
	}
}

func TestZCorrectionPlaneIsExact(t *testing.T) {
	plane := func(x, y float64) float64 { return 0.001*x - 0.002*y + 0.05 }
	m := meshFrom(plane)
	for _, p := range [][2]float64{{0, 0}, {200, 210}, {20, 20}, {100, 100}, {195, 0}, {0, 210}, {57.3, 133.1}} {
		if got := m.ZCorrection(p[0], p[1]); !near(got, plane(p[0], p[1])) {
			t.Errorf("Z(%v) = %v, want %v", p, got, plane(p[0], p[1]))
		}
	}
}

func TestZCorrectionBilinearAndExtrapolation(t *testing.T) {
	m := NewMesh(sampleGeometry)
	for i := range m.Z {
		for j := range m.Z[i] {
			m.Z[i][j] = 0
		}
	}
	m.Z[0][0], m.Z[1][0], m.Z[0][1], m.Z[1][1] = 0.1, 0.3, -0.1, 0.5
	// At mesh points.
	if !near(m.ZCorrection(20, 20), 0.1) || !near(m.ZCorrection(63.75, 65), 0.5) {
		t.Error("mesh point values")
	}
	// Cell centre = mean of corners.
	if got := m.ZCorrection(20+43.75/2, 20+45.0/2); !near(got, 0.2) {
		t.Errorf("centre = %v", got)
	}
	// Bed corner (0,0) extrapolates from cell (0,0):
	// tx = (0-20)/43.75, ty = (0-20)/45.
	tx, ty := -20/43.75, -20/45.0
	z1 := 0.1 + (0.3-0.1)*tx
	z2 := -0.1 + (0.5+0.1)*tx
	want := z1 + (z2-z1)*ty
	if got := m.ZCorrection(0, 0); !near(got, want) {
		t.Errorf("extrapolated corner = %v, want %v", got, want)
	}
	// Exactly on the max edge uses the last cell (clamped), not out of range.
	if got := m.ZCorrection(195, 200); !near(got, 0) {
		t.Errorf("max corner = %v", got)
	}
	// Beyond the max edge extrapolates from the last cell.
	m.Z[4][4] = 0.45
	if got := m.ZCorrection(195+43.75, 200); !near(got, 0.9) {
		t.Errorf("beyond max = %v", got)
	}
}

func TestZCorrectionNaNIsZero(t *testing.T) {
	m := meshFrom(func(x, y float64) float64 { return 0.2 })
	m.Z[0][0] = math.NaN()
	if got := m.ZCorrection(30, 30); got != 0 {
		t.Errorf("NaN cell = %v, want 0", got)
	}
	if got := m.ZCorrection(150, 150); !near(got, 0.2) {
		t.Errorf("other cell = %v", got)
	}
}

func TestGuessedPointsRoundTrip(t *testing.T) {
	_, snap, err := ParseReports(sampleHuman + sampleReport)
	if err != nil {
		t.Fatal(err)
	}
	g := NewGuessedPoints(snap)
	if !g.Contains(4, 4) || g.Contains(0, 0) || !g.Matches(snap) {
		t.Fatalf("guessed = %+v", g)
	}
	path := filepath.Join(t.TempDir(), "sub", "g.json")
	if got, err := LoadGuessedPoints(path); got != nil || err != nil {
		t.Fatalf("missing file: %v %v", got, err)
	}
	if err := SaveGuessedPoints(path, g); err != nil {
		t.Fatal(err)
	}
	got, err := LoadGuessedPoints(path)
	if err != nil || got == nil || got.Geometry != sampleGeometry || !got.Contains(4, 4) || len(got.Points) != 1 {
		t.Fatalf("loaded %+v %v", got, err)
	}
	if got.Matches(NewMesh(Geometry{MinX: 20, MaxX: 195, MinY: 20, MaxY: 200, NX: 3, NY: 3})) {
		t.Error("should not match 3x3")
	}
	other := sampleGeometry
	other.MaxX = 220 // same counts, different bounds
	if got.Matches(NewMesh(other)) {
		t.Error("should not match different bounds")
	}
	unbounded := NewMesh(Geometry{NX: 5, NY: 5})
	if got.Matches(unbounded) {
		t.Error("should not match a mesh without geometry")
	}
	var nilG *GuessedPoints
	if nilG.Contains(0, 0) || nilG.Matches(snap) {
		t.Error("nil set")
	}
}

func TestGuessedWithEdited(t *testing.T) {
	g := Geometry{MinX: 0, MaxX: 10, MinY: 0, MaxY: 10, NX: 2, NY: 2}
	m := NewMesh(g)
	gp := &GuessedPoints{Geometry: g, Points: [][2]int{{0, 0}, {1, 1}}}
	e := gp.WithEdited(m, 1, 1)
	if e.Contains(1, 1) || !e.Contains(0, 0) || !e.IsEdited(1, 1) || !e.GuessedKnown(m) {
		t.Errorf("edited: %+v", e)
	}
	if gp.IsEdited(1, 1) || !gp.Contains(1, 1) {
		t.Error("original modified")
	}
	// No matching record: guessed points become unknown.
	var none *GuessedPoints
	e = none.WithEdited(m, 0, 1)
	if !e.IsEdited(0, 1) || e.GuessedKnown(m) || !e.Matches(m) {
		t.Errorf("new: %+v", e)
	}
}
