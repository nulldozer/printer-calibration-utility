package printer

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// GuessedPoints records which mesh points were not probed by `G29 P1` and
// were therefore filled in ("guessed") by `G29 P3`. The printer does not
// remember this, so it is persisted locally.
//
// The set is keyed by the full mesh geometry (bounds and point counts), so
// it is ignored for a mesh from a differently configured printer.
type GuessedPoints struct {
	Geometry Geometry `json:"geometry"`
	Points   [][2]int `json:"points"` // (i, j) mesh indexes, j = 0 is the front row
	Updated  string   `json:"updated,omitempty"`
	// PointsUnknown is set when the record was created by a manual edit
	// without knowing which points P3 guessed; Points is then empty.
	PointsUnknown bool `json:"points_unknown,omitempty"`
	// Edited lists points set by hand in the mesh editor since the last
	// routine run. An edited point is no longer in Points.
	Edited [][2]int `json:"edited,omitempty"`
}

func containsPoint(pts [][2]int, i, j int) bool {
	for _, p := range pts {
		if p[0] == i && p[1] == j {
			return true
		}
	}
	return false
}

// GuessedKnown reports whether g says which points of m were guessed.
func (g *GuessedPoints) GuessedKnown(m *Mesh) bool {
	return g.Matches(m) && !g.PointsUnknown
}

// IsEdited reports whether (i, j) was set by hand.
func (g *GuessedPoints) IsEdited(i, j int) bool {
	return g != nil && containsPoint(g.Edited, i, j)
}

// WithEdited returns a copy of g (or a new record for m's geometry if g
// doesn't match m) with (i, j) marked as edited and no longer guessed.
func (g *GuessedPoints) WithEdited(m *Mesh, i, j int) *GuessedPoints {
	var n GuessedPoints
	if g.Matches(m) {
		n = *g
		n.Points = nil
		for _, p := range g.Points {
			if p[0] != i || p[1] != j {
				n.Points = append(n.Points, p)
			}
		}
		n.Edited = append([][2]int(nil), g.Edited...)
	} else {
		n = GuessedPoints{Geometry: m.Geometry, PointsUnknown: true}
	}
	if n.Points == nil {
		n.Points = [][2]int{}
	}
	if !containsPoint(n.Edited, i, j) {
		n.Edited = append(n.Edited, [2]int{i, j})
	}
	n.Updated = time.Now().Format(time.RFC3339)
	return &n
}

// NewGuessedPoints builds the guessed set from the snapshot taken right after
// `G29 P1`: every undefined point in it is one P3 will fill. The snapshot
// should be Bounded; otherwise the set will never match a mesh.
func NewGuessedPoints(snapshot *Mesh) *GuessedPoints {
	pts := snapshot.NaNPoints()
	if pts == nil {
		pts = [][2]int{}
	}
	return &GuessedPoints{
		Geometry: snapshot.Geometry,
		Points:   pts,
		Updated:  time.Now().Format(time.RFC3339),
	}
}

// Contains reports whether (i, j) was guessed.
func (g *GuessedPoints) Contains(i, j int) bool {
	return g != nil && containsPoint(g.Points, i, j)
}

// Matches reports whether g applies to m: same bounds and point counts.
func (g *GuessedPoints) Matches(m *Mesh) bool {
	return g != nil && m != nil && m.Bounded && g.Geometry.Valid() && g.Geometry == m.Geometry
}

// DefaultGuessedPointsPath is
// os.UserConfigDir()/printer-calibration-utility/ubl_guessed_points.json.
func DefaultGuessedPointsPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "printer-calibration-utility", "ubl_guessed_points.json"), nil
}

// LoadGuessedPoints reads the set from path. A missing file returns (nil, nil).
func LoadGuessedPoints(path string) (*GuessedPoints, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var g GuessedPoints
	if err := json.Unmarshal(data, &g); err != nil {
		return nil, err
	}
	return &g, nil
}

// SaveGuessedPoints writes the set to path, creating the directory.
func SaveGuessedPoints(path string, g *GuessedPoints) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
