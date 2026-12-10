package site

import (
	"math"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/store"
)

func TestBuildRealmMapFitsPlayers(t *testing.T) {
	m := buildRealmMap([]mapPlayer{
		{UID: "a", Name: "West", X: 1000, Z: 5000},
		{UID: "b", Name: "East", X: 3000, Z: 5000},
		{UID: "c", Name: "North", X: 2000, Z: 4500}, // north is -Z
	}, 0, nil, nil)
	dot := map[string]mapDot{}
	for _, d := range m.Dots {
		dot[d.Name] = d
	}
	// The x span (2000) is the wider fit, so the extremes touch the padded edges.
	if got := dot["West"].X; got != mapPadX {
		t.Errorf("West at x=%v, want the left padding %v", got, mapPadX)
	}
	if got := dot["East"].X; got != mapW-mapPadX {
		t.Errorf("East at x=%v, want %v", got, mapW-mapPadX)
	}
	// North (lower Z) is drawn above the others.
	if dot["North"].Y >= dot["West"].Y {
		t.Errorf("North y=%v should be above West y=%v", dot["North"].Y, dot["West"].Y)
	}
	// One scale on both axes: 1000 blocks east and 500 north keep their 2:1 ratio.
	dx := dot["North"].X - dot["West"].X
	dy := dot["West"].Y - dot["North"].Y
	if math.Abs(dx/dy-2) > 0.01 {
		t.Errorf("x:y distance ratio = %.3f, want 2 (uniform scale)", dx/dy)
	}
	// The narrower axis is centred.
	if mid := (dot["North"].Y + dot["West"].Y) / 2; math.Abs(mid-mapH/2) > 1 {
		t.Errorf("vertical midpoint %v, want centred at %v", mid, mapH/2)
	}
	if m.Scale.Length <= 0 || !strings.HasSuffix(m.Scale.Label, " blocks") {
		t.Errorf("scale bar = %+v", m.Scale)
	}
}

func TestBuildRealmMapLonePlayerAndEmpty(t *testing.T) {
	spawnX, spawnZ := 1000.0, 1000.0
	m := buildRealmMap([]mapPlayer{{UID: "a", Name: "Solo", X: 1010, Z: 990}}, 2, &spawnX, &spawnZ)
	d := m.Dots[0]
	if d.X != mapW/2 || d.Y != mapH/2 {
		t.Errorf("a lone player should be centred, got (%v, %v)", d.X, d.Y)
	}
	// Tooltips use HUD coordinates, relative to spawn.
	if d.Position != "X 10, Z -10" {
		t.Errorf("position = %q", d.Position)
	}
	// Spawn is 10 blocks away, inside the minimum 100-block view, so it's marked.
	if m.Spawn == nil {
		t.Error("spawn should be marked when in view")
	}
	if m.Offworld != 2 {
		t.Errorf("offworld = %d", m.Offworld)
	}
	if e := buildRealmMap(nil, 0, nil, nil); !e.Empty || len(e.Dots) != 0 {
		t.Errorf("empty map = %+v", e)
	}
}

func TestMapDotID(t *testing.T) {
	a, b := mapDotID("+5NkOr2Rcv/QQ="), mapDotID("+5NkOr2Rcv/QQ=")
	if a != b {
		t.Error("dot ids must be stable, or live updates replace dots instead of moving them")
	}
	if !regexp.MustCompile(`^map-[0-9a-f]+$`).MatchString(a) {
		t.Errorf("dot id %q isn't safe as an element id", a)
	}
	if mapDotID("other") == a {
		t.Error("different players got the same id")
	}
}

func TestDotColors(t *testing.T) {
	at := func(day int) *time.Time {
		v := time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC)
		return &v
	}
	gules, azure, vert := "#9b2d20", "#2f5f9e", "#3d7a36"
	member := func(uid, faction, level, primary string, joined *time.Time) store.GroupMember {
		return store.GroupMember{PlayerUID: uid, GroupName: faction, Level: level, PrimaryColor: primary, SecondaryColor: "or", JoinedAt: joined}
	}
	got := dotColors([]store.GroupMember{
		// Jorund: a member of both; he joined the Iron Pact first, so it wins despite "Saltmarsh"
		// sorting first.
		member("jorund", "Saltmarsh Traders", "member", "azure", at(5)),
		member("jorund", "The Iron Pact", "member", "gules", at(2)),
		// Ann leads the Traders: leading beats a longer plain membership.
		member("ann", "Order of the Oak", "member", "vert", at(1)),
		member("ann", "Saltmarsh Traders", "owner", "azure", at(9)),
		// Bo leads an uncoloured faction, so his coloured membership colours him.
		member("bo", "Plain Guild", "owner", "", at(1)),
		member("bo", "Order of the Oak", "member", "vert", at(3)),
		// Cy: a known join time beats an unknown one.
		member("cy", "Saltmarsh Traders", "member", "azure", nil),
		member("cy", "The Iron Pact", "member", "gules", at(8)),
		// Di: no coloured faction at all.
		member("di", "Plain Guild", "member", "", at(1)),
	})
	want := map[string]string{"jorund": gules, "ann": azure, "bo": vert, "cy": gules}
	for uid, c := range want {
		if got[uid] != c {
			t.Errorf("%s = %q, want %q", uid, got[uid], c)
		}
	}
	if _, ok := got["di"]; ok {
		t.Error("a player with no coloured faction should get the default colour")
	}
}

func TestTrailSegments(t *testing.T) {
	project := func(x, z float64) (float64, float64) { return x, z }
	at := func(x, z float64, secsAgo int, dim int) trailPoint {
		return trailPoint{X: x, Z: z, Dimension: dim, Age: time.Duration(secsAgo) * time.Second}
	}
	segs := trailSegments([]trailPoint{
		at(0, 0, 290, 0),
		at(10, 0, 285, 0),   // kept: old, so faint
		at(500, 0, 280, 0),  // a teleport: skipped
		at(510, 0, 275, 0),  // kept
		at(520, 0, 200, 0),  // after a 75s gap: skipped
		at(530, 0, 195, 0),  // kept
		at(530, 0, 190, 0),  // standing still: skipped
		at(530, 10, 185, 1), // into another dimension: skipped
		at(530, 20, 180, 1), // in another dimension: skipped
		at(540, 20, 175, 0), // back: skipped (from a dimension-1 point)
		at(550, 20, 5, 0),   // after a long gap: skipped
		at(560, 20, 0, 0),   // kept: newest, strongest
	}, project)
	if len(segs) != 4 {
		t.Fatalf("got %d segments, want 4: %+v", len(segs), segs)
	}
	if first, last := segs[0], segs[len(segs)-1]; first.Opacity >= last.Opacity || last.Opacity != mapTrailMaxOpacity {
		t.Errorf("opacity should rise to %v for the newest: first %v, last %v", mapTrailMaxOpacity, first.Opacity, last.Opacity)
	}
}
