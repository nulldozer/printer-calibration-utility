package printer

import (
	"regexp"
	"strconv"
	"strings"
)

var rePosition = regexp.MustCompile(`^X:(-?[0-9.]+) Y:(-?[0-9.]+) Z:(-?[0-9.]+)`)

// Position is a head position reported by M114.
type Position struct{ X, Y, Z float64 }

// ParsePosition parses an M114 report ("X:20.00 Y:20.00 Z:0.30 E:0.00 Count
// X:...").
func ParsePosition(line string) (Position, bool) {
	m := rePosition.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return Position{}, false
	}
	var v [3]float64
	for k := range v {
		f, err := strconv.ParseFloat(m[k+1], 64)
		if err != nil {
			return Position{}, false
		}
		v[k] = f
	}
	return Position{v[0], v[1], v[2]}, true
}

// ParseFadeHeight parses the "Fade Height" line every M420 prints
// (M420.cpp): "echo:Fade Height 10.00" or "echo:Fade Height OFF". height is 0
// when fading is off.
func ParseFadeHeight(line string) (height float64, ok bool) {
	body := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "echo:"))
	rest, found := strings.CutPrefix(body, "Fade Height")
	if !found {
		return 0, false
	}
	rest = strings.TrimSpace(rest)
	if strings.EqualFold(rest, "off") {
		return 0, true
	}
	f, err := strconv.ParseFloat(rest, 64)
	if err != nil || f < 0 {
		return 0, false
	}
	return f, true
}

// FadeFactor is Marlin's Planner::fade_scaling_factor_for_z: the fraction of
// the mesh correction applied at logical height z.
func FadeFactor(z, fadeHeight float64) float64 {
	if fadeHeight <= 0 || z <= 0 {
		return 1
	}
	if z >= fadeHeight {
		return 0
	}
	return 1 - z/fadeHeight
}

// BedHeightUnderNozzle returns the physical height of the nozzle (relative
// to the Z=0 the mesh is measured against) when it is at a mesh point whose
// value is meshZ and its logical height is z, with leveling on: z +
// meshZ*fade(z). Setting the point to this value makes logical Z=0 put the
// nozzle exactly where it is now.
func BedHeightUnderNozzle(z, meshZ, fadeHeight float64) float64 {
	return z + meshZ*FadeFactor(z, fadeHeight)
}
