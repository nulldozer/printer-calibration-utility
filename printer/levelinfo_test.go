package printer

import "testing"

func detect(armed bool, lines ...string) (LevelingType, bool) {
	var d LevelingDetector
	if armed {
		d.Arm()
	}
	for _, l := range lines {
		if t, done := d.Feed(l); done {
			return t, true
		}
	}
	return LevelingUnknown, false
}

// M420 V responses, assembled from Marlin/src/gcode/bedlevel/M420.cpp and
// the functions it calls.
var (
	m420UBLValid = []string{
		"", "Bed Topography Report:", "",
		"    ( 20,200)                      (195,200)",
		"        0       1       2       3       4",
		" 4 | +0.40   +0.41   +0.42   +0.43   +0.44",
		"   |",
		" 3 | +0.30   +0.31   +0.32   +0.33   +0.34",
		"   |",
		" 2 | +0.20   +0.21   +0.22   +0.23   +0.24",
		"   |",
		" 1 | +0.10   +0.11   +0.12   +0.13   +0.14",
		"   |",
		" 0 |[-0.05]  +0.01   +0.02   +0.03   +0.04",
		"        0       1       2       3       4",
		"    ( 20, 20)                      (195, 20)",
		"",
		"Mesh is valid",
		"Storage slot: 0",
		"echo:Bed Leveling ON",
		"echo:Fade Height 10.00",
		"ok",
	}
	m420UBLInvalid = []string{
		"", "Bed Topography Report:", "",
		"    ( 20,200)                      (195,200)",
		"        0       1       2       3       4",
		" 4 |   .       .       .       .       .",
		" 0 |   .       .       .       .       .",
		"        0       1       2       3       4",
		"    ( 20, 20)                      (195, 20)",
		"",
		"Mesh is invalid",
		"Storage slot: -1",
		"echo:Invalid mesh.",
		"echo:Bed Leveling OFF",
		"ok",
	}
	m420Bilinear = []string{
		"Bilinear Leveling Grid:",
		"      0      1      2",
		" 0 +0.010 +0.020 +0.030",
		" 1 +0.010 +0.020 +0.030",
		" 2 +0.010 +0.020 +0.030",
		"echo:Bed Leveling ON",
		"ok",
	}
	m420BilinearInvalid = []string{
		"echo:Invalid mesh.",
		"echo:Bed Leveling OFF",
		"ok",
	}
	m420MBL = []string{
		"Mesh Bed Level data:",
		"Num X,Y: 3,3",
		"Z offset: 0.00000",
		"Measured points:",
		"echo:Bed Leveling ON",
		"ok",
	}
	m420Planar = []string{
		"Bed Level Correction Matrix:",
		"+0.999999 +0.000000 -0.001200",
		"echo:Bed Leveling ON",
		"ok",
	}
	m420Unknown = []string{
		"echo:Unknown command: \"M420 V\"",
		"ok",
	}
)

func TestLevelingDetector(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		want  LevelingType
		done  bool
	}{
		{"UBL valid", m420UBLValid, LevelingUBL, true},
		{"UBL invalid", m420UBLInvalid, LevelingUBL, true},
		{"bilinear", m420Bilinear, LevelingNotUBL, true},
		{"bilinear invalid grid", m420BilinearInvalid, LevelingUnrecognised, true},
		{"MBL", m420MBL, LevelingNotUBL, true},
		{"planar", m420Planar, LevelingNotUBL, true},
		{"no leveling", m420Unknown, LevelingNotUBL, true},
		{"no answer", nil, LevelingUnknown, false},
		{"only chatter", []string{"ok", " T:25.0 /0.0 B:24.0 /0.0", "echo:busy: processing"}, LevelingUnknown, false},
	}
	for _, c := range cases {
		got, done := detect(true, c.lines...)
		if got != c.want || done != c.done {
			t.Errorf("%s: got %v done=%v, want %v done=%v", c.name, got, done, c.want, c.done)
		}
	}
	// The UBL detection comes from the UBL-only lines, before "Bed Leveling".
	var d LevelingDetector
	d.Arm()
	for i, l := range m420UBLValid {
		if lt, done := d.Feed(l); done {
			if lt != LevelingUBL || l != "Mesh is valid" {
				t.Errorf("decided %v at line %d %q", lt, i, l)
			}
			break
		}
	}
	// Boot banner (report_state) decides even when not armed.
	if got, done := detect(false, "start", "echo:Marlin 2.1.2", "Unified Bed Leveling System v1.01 inactive"); !done || got != LevelingUBL {
		t.Errorf("banner: %v %v", got, done)
	}
	// Unarmed: other markers are ignored (e.g. "Mesh is valid" from M420 L0).
	if _, done := detect(false, m420Bilinear...); done {
		t.Error("unarmed detector must ignore non-banner lines")
	}
}

func TestM420VAlsoGivesGeometry(t *testing.T) {
	var p MeshReportParser
	var got *Geometry
	for _, l := range m420UBLValid {
		if ev := p.Feed(l); ev.Geometry != nil {
			got = ev.Geometry
		}
	}
	want := Geometry{MinX: 20, MaxX: 195, MinY: 20, MaxY: 200, NX: 5, NY: 5}
	if got == nil || *got != want {
		t.Errorf("geometry %+v", got)
	}
}

func TestParseSoftLimits(t *testing.T) {
	s, ok := ParseSoftLimits("echo:  Min:  X0.00 Y-3.50 Z0.00   Max:  X200.00 Y210.00 Z200.00")
	if !ok || *s != (SoftLimits{MinX: 0, MinY: -3.5, MaxX: 200, MaxY: 210}) {
		t.Fatalf("got %+v %v", s, ok)
	}
	if _, ok := ParseSoftLimits("echo:  M211 S1 ; ON"); ok {
		t.Error("not a limits line")
	}
}

func TestPlotExtents(t *testing.T) {
	g := Geometry{MinX: 20, MaxX: 195, MinY: 20, MaxY: 200, NX: 5, NY: 5}
	e := PlotExtents(g, &SoftLimits{MinX: 0, MaxX: 200, MinY: 0, MaxY: 210})
	if e != (Extents{MinX: 0, MaxX: 200, MinY: 0, MaxY: 210}) {
		t.Errorf("soft: %+v", e)
	}
	e = PlotExtents(g, nil)
	if e != (Extents{MinX: 0, MaxX: 215, MinY: 0, MaxY: 220, Approximate: true}) {
		t.Errorf("approx: %+v", e)
	}
	neg := Geometry{MinX: -10, MaxX: 100, MinY: 5, MaxY: 100, NX: 3, NY: 3}
	e = PlotExtents(neg, nil)
	if e.MinX != -10 || e.MaxX != 100 || e.MinY != 0 || e.MaxY != 105 {
		t.Errorf("negative: %+v", e)
	}
	// Soft limits narrower than the mesh are widened to include it.
	e = PlotExtents(g, &SoftLimits{MinX: 30, MaxX: 190, MinY: 0, MaxY: 210})
	if e.MinX != 20 || e.MaxX != 195 {
		t.Errorf("widen: %+v", e)
	}
}
