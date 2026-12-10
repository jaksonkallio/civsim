package site

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"time"
)

// The realm map is a relative picture of where online players are, not a rendering of the
// world: the view fits everyone, at one scale on both axes so distances stay true, and refits as
// they move. It is drawn as SVG on the server like the charts.

const (
	mapW = 1000.0
	mapH = 620.0
	// Inner margin, so dots on the edge of the fitted area keep room for their name labels.
	mapPadX = 90.0
	mapPadY = 60.0
	// The smallest span the view will show, in blocks: a lone player (or a tight huddle)
	// shouldn't zoom in until a few steps look like a journey.
	mapMinSpan = 100.0
)

// mapPlayer is an online player in the overworld, in absolute world coordinates.
type mapPlayer struct {
	UID, Name, URL string
	X, Z           float64
	Color          string // faction colour (#rrggbb from the palette), or "" for the default ink
	Trail          []trailPoint
}

// trailPoint is a recent position, in absolute world coordinates.
type trailPoint struct {
	X, Z      float64
	Dimension int
	Age       time.Duration // how long ago
}

type mapDot struct {
	ID       string // stable per player, so a live update moves the dot rather than replacing it
	Name     string
	URL      string
	X, Y     float64 // map units
	Color    string
	Position string // the in-game coordinates, for the tooltip
	Trail    []trailSegment
}

// trailSegment is one piece of a dotted trail, fainter the older it is.
type trailSegment struct {
	X1, Y1, X2, Y2 float64
	Opacity        float64
}

type mapLine struct{ Pos float64 }

type realmMap struct {
	W, H float64
	// Fixed furniture, precomputed because templates can't do arithmetic.
	FrameW, FrameH, CompassX, ScaleY, MidX, MidY float64
	Dots                                         []mapDot
	GridX                                        []mapLine // vertical lines, at map x
	GridY                                        []mapLine // horizontal lines, at map y
	Scale                                        scaleBar
	Spawn                                        *mapDot // the spawn marker, when spawn is known and within view
	Empty                                        bool
	Offworld                                     int // online players in other dimensions, not drawn
}

type scaleBar struct {
	Length float64 // map units
	Label  string
}

// buildRealmMap fits players into the map. spawnX/spawnZ, when known, are where the in-game
// HUD measures from: positions in tooltips are relative to them, and spawn is marked if in view.
func buildRealmMap(players []mapPlayer, offworld int, spawnX, spawnZ *float64) realmMap {
	m := realmMap{W: mapW, H: mapH, Offworld: offworld,
		FrameW: mapW - 16, FrameH: mapH - 16, CompassX: mapW - 56, ScaleY: mapH - 34, MidX: mapW / 2, MidY: mapH / 2}
	if len(players) == 0 {
		m.Empty = true
		return m
	}

	minX, maxX := players[0].X, players[0].X
	minZ, maxZ := players[0].Z, players[0].Z
	for _, p := range players[1:] {
		minX, maxX = math.Min(minX, p.X), math.Max(maxX, p.X)
		minZ, maxZ = math.Min(minZ, p.Z), math.Max(maxZ, p.Z)
	}
	// Widen a too-small span around its centre.
	widen := func(lo, hi float64) (float64, float64) {
		if hi-lo >= mapMinSpan {
			return lo, hi
		}
		mid := (lo + hi) / 2
		return mid - mapMinSpan/2, mid + mapMinSpan/2
	}
	minX, maxX = widen(minX, maxX)
	minZ, maxZ = widen(minZ, maxZ)

	// One scale for both axes: whichever is the tighter fit decides, and the other axis is
	// centred. North (-Z) is up, which is just Z increasing down the page.
	innerW, innerH := mapW-2*mapPadX, mapH-2*mapPadY
	scale := math.Min(innerW/(maxX-minX), innerH/(maxZ-minZ))
	offX := mapPadX + (innerW-(maxX-minX)*scale)/2
	offY := mapPadY + (innerH-(maxZ-minZ)*scale)/2
	project := func(x, z float64) (float64, float64) {
		return round1(offX + (x-minX)*scale), round1(offY + (z-minZ)*scale)
	}

	for _, p := range players {
		x, y := project(p.X, p.Z)
		m.Dots = append(m.Dots, mapDot{
			ID: mapDotID(p.UID), Name: p.Name, URL: p.URL, X: x, Y: y, Color: p.Color,
			Position: hudPosition(p.X, p.Z, spawnX, spawnZ),
			Trail:    trailSegments(p.Trail, project),
		})
	}
	// Draw in a stable order (by name), so a dot's place in the document doesn't shuffle.
	sort.Slice(m.Dots, func(i, j int) bool { return m.Dots[i].Name < m.Dots[j].Name })

	// Grid lines at round world coordinates, about six across the wider axis.
	step := niceStep(math.Max(mapW, mapH) / scale / 6)
	worldLeft, worldTop := minX-offX/scale, minZ-offY/scale
	for wx := math.Ceil(worldLeft/step) * step; wx <= worldLeft+mapW/scale; wx += step {
		x, _ := project(wx, minZ)
		m.GridX = append(m.GridX, mapLine{Pos: x})
	}
	for wz := math.Ceil(worldTop/step) * step; wz <= worldTop+mapH/scale; wz += step {
		_, y := project(minX, wz)
		m.GridY = append(m.GridY, mapLine{Pos: y})
	}

	// A scale bar about a fifth of the map wide, at a round length.
	blocks := niceStep(mapW / scale / 5)
	m.Scale = scaleBar{Length: round1(blocks * scale), Label: formatCount(int64(blocks)) + " blocks"}

	if spawnX != nil && spawnZ != nil {
		x, y := project(*spawnX, *spawnZ)
		if x >= 0 && x <= mapW && y >= 0 && y <= mapH {
			m.Spawn = &mapDot{X: x, Y: y}
		}
	}
	return m
}

// niceStep rounds up to 1, 2 or 5 times a power of ten (at least 1).
func niceStep(v float64) float64 {
	if v <= 1 {
		return 1
	}
	pow := math.Pow(10, math.Floor(math.Log10(v)))
	for _, f := range []float64{1, 2, 5, 10} {
		if f*pow >= v {
			return f * pow
		}
	}
	return 10 * pow
}

// hudPosition gives coordinates as the in-game HUD shows them: relative to spawn when known.
func hudPosition(x, z float64, spawnX, spawnZ *float64) string {
	if spawnX != nil && spawnZ != nil {
		x, z = x-*spawnX, z-*spawnZ
	}
	return fmt.Sprintf("X %s, Z %s", formatCount(int64(math.Round(x))), formatCount(int64(math.Round(z))))
}

// mapDotID derives a stable element id from a player uid, which can contain characters that
// aren't valid in an id (Vintage Story uids are base64).
func mapDotID(uid string) string {
	sum := sha256.Sum256([]byte(uid))
	return "map-" + hex.EncodeToString(sum[:6])
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

const (
	// mapTrailSpan is how much recent movement a trail shows.
	mapTrailSpan = 5 * time.Minute
	// A step longer than this between consecutive samples is a teleport or respawn, not a walk:
	// the trail breaks there rather than drawing a line across the map. The mod samples every 5s,
	// and even riding fast covers well under this.
	mapTrailMaxStep = 150.0
	// Samples further apart than this (the player was offline, or batches were lost) break the
	// trail too.
	mapTrailMaxGap = 20 * time.Second
	// The newest segment's opacity; older ones fade linearly to nothing at mapTrailSpan.
	mapTrailMaxOpacity = 0.75
)

// trailSegments turns a player's recent positions (oldest first) into fading segments, skipping
// teleports, gaps and anything outside the overworld.
func trailSegments(points []trailPoint, project func(x, z float64) (float64, float64)) []trailSegment {
	var segs []trailSegment
	for i := 1; i < len(points); i++ {
		a, b := points[i-1], points[i]
		if a.Dimension != 0 || b.Dimension != 0 || a.Age-b.Age > mapTrailMaxGap ||
			math.Hypot(b.X-a.X, b.Z-a.Z) > mapTrailMaxStep {
			continue
		}
		opacity := mapTrailMaxOpacity * (1 - float64(b.Age)/float64(mapTrailSpan))
		if opacity < 0.03 {
			continue
		}
		x1, y1 := project(a.X, a.Z)
		x2, y2 := project(b.X, b.Z)
		if x1 == x2 && y1 == y2 {
			continue // standing still draws nothing
		}
		segs = append(segs, trailSegment{X1: x1, Y1: y1, X2: x2, Y2: y2, Opacity: math.Round(opacity*100) / 100})
	}
	return segs
}
