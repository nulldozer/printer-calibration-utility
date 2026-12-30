package printer

import (
	"regexp"
	"strconv"
	"time"
)

// ProbeProgress follows `G29 P1` (UBL automatic probing) from its serial
// output and estimates the time remaining.
//
// Signal (Marlin source and session logs): before probing each point,
// probe_entire_mesh (Marlin/src/feature/bedlevel/ubl/ubl_G29.cpp) prints
//
//	Probing mesh point 7/25.
//
// so point N's line means N-1 points are done. On this printer the lines
// come every ~6-7s, and after the last one there is a ~10s tail (probe,
// raise, report position) before the "ok".
//
// Firmware that doesn't print these lines (or prints them in another form)
// simply never gives an estimate: Point stays 0. A point number that goes
// backwards or a changed total starts the estimate over.
type ProbeProgress struct {
	Point, Total int // last announced point (1-based) and the point count

	firstPoint int       // first point seen, for the average
	firstAt    time.Time // when firstPoint was announced
	lastAt     time.Time // when Point was announced
}

var reProbePoint = regexp.MustCompile(`Probing mesh point\s+(\d+)\s*/\s*(\d+)`)

// ParseProbePoint extracts N and total from a "Probing mesh point N/total"
// line.
func ParseProbePoint(line string) (n, total int, ok bool) {
	m := reProbePoint.FindStringSubmatch(line)
	if m == nil {
		return 0, 0, false
	}
	n, err1 := strconv.Atoi(m[1])
	total, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil || total <= 0 || n < 1 || n > total {
		return 0, 0, false
	}
	return n, total, true
}

// Feed processes one line received at now. It reports whether the line was
// a usable progress line.
func (p *ProbeProgress) Feed(line string, now time.Time) bool {
	n, total, ok := ParseProbePoint(line)
	if !ok {
		return false
	}
	switch {
	case p.Point == 0 || total != p.Total || n < p.Point:
		// First line, or a new/restarted run: start the average over.
		*p = ProbeProgress{Point: n, Total: total, firstPoint: n, firstAt: now, lastAt: now}
	case n > p.Point:
		p.Point, p.lastAt = n, now
	}
	// n == p.Point: a repeated line; keep the original time.
	return true
}

// Started reports whether a progress line has been seen.
func (p *ProbeProgress) Started() bool { return p.Point > 0 }

// AvgPerPoint is the average time between point announcements so far, or 0
// until two different points have been seen.
func (p *ProbeProgress) AvgPerPoint() time.Duration {
	if p.Point <= p.firstPoint {
		return 0
	}
	return p.lastAt.Sub(p.firstAt) / time.Duration(p.Point-p.firstPoint)
}

// Estimate returns the fraction done (0..1) and the time remaining at now.
// The fraction advances within the current point by the average, so it
// moves smoothly between lines. known is false until there is an average;
// the fraction then counts only finished points. remaining never goes below
// zero (a slow point just shows as nothing left).
func (p *ProbeProgress) Estimate(now time.Time) (fraction float64, remaining time.Duration, known bool) {
	if p.Point == 0 {
		return 0, 0, false
	}
	done := float64(p.Point - 1)
	avg := p.AvgPerPoint()
	if avg <= 0 {
		return done / float64(p.Total), 0, false
	}
	since := now.Sub(p.lastAt)
	if since < 0 {
		since = 0
	}
	done += min(1, float64(since)/float64(avg))
	left := p.Total - p.Point + 1 // the current point is still being probed
	remaining = time.Duration(left)*avg - since
	if remaining < 0 {
		remaining = 0
	}
	return done / float64(p.Total), remaining, true
}
