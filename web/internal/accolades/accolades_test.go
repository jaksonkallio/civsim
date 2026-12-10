package accolades

import (
	"testing"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/store"
)

func standing(t *testing.T, ss []Standing, key string) Standing {
	t.Helper()
	for _, s := range ss {
		if s.Key == key {
			return s
		}
	}
	t.Fatalf("no accolade %q", key)
	return Standing{}
}

func TestRank(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	y := func(v float64) *float64 { return &v }
	players := []store.PlayerMetrics{
		{UID: "a", Name: "Ann", FirstSeenAt: t0, BlocksPlaced: 50, BlocksBroken: 50, PvPKills: 2, DeepestY: y(40), MinutesPlayed: 600},
		{UID: "b", Name: "Bo", FirstSeenAt: t0.Add(time.Hour), BlocksPlaced: 100, PvPKills: 2, DeepestY: y(12), MinutesPlayed: 60, TravelBlocks: 900},
		{UID: "c", Name: "Cy", FirstSeenAt: t0.Add(2 * time.Hour), BlocksBroken: 30, DeepestY: y(80)},
	}
	ss := Rank(players)

	// Builder: Ann 100 vs Bo 100 tie; Ann arrived first, so she keeps it. Cy is third.
	if b := standing(t, ss, "builder"); b.Champion.UID != "a" || b.RunnerUp.UID != "b" {
		t.Errorf("builder = %+v / %+v", b.Champion, b.RunnerUp)
	}
	// Delver: the lowest Y wins.
	if d := standing(t, ss, "delver"); d.Champion.UID != "b" || d.Champion.Value != 12 || d.RunnerUp.UID != "a" {
		t.Errorf("delver = %+v / %+v", d.Champion, d.RunnerUp)
	}
	// Wayfarer: only Bo travelled; nobody else competes, so there is no runner-up.
	if w := standing(t, ss, "wayfarer"); w.Champion.UID != "b" || w.RunnerUp != nil {
		t.Errorf("wayfarer = %+v / %+v", w.Champion, w.RunnerUp)
	}
	// Hunter: nobody has slain an animal; unclaimed.
	if h := standing(t, ss, "hunter"); h.Champion != nil {
		t.Errorf("hunter should be unclaimed, got %+v", h.Champion)
	}

	// Ann holds Builder, Ruthless (tie, arrived first) and Devoted; Builder comes first.
	held := Held(ss, "a")
	if len(held) != 3 || held[0].Key != "builder" || held[1].Key != "ruthless" || held[2].Key != "devoted" {
		t.Errorf("Ann holds %v", keys(held))
	}
	if held := Held(ss, "c"); len(held) != 0 {
		t.Errorf("Cy holds %v, want none", keys(held))
	}
}

func keys(ds []Definition) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Key)
	}
	return out
}

func TestNewerAccolades(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	y := func(v float64) *float64 { return &v }
	ss := Rank([]store.PlayerMetrics{
		{UID: "a", Name: "Ann", FirstSeenAt: t0, HighestY: y(180), MessagesSent: 40, Deaths: 3, FactionsJoined: 1},
		{UID: "b", Name: "Bo", FirstSeenAt: t0.Add(time.Hour), HighestY: y(220), MessagesSent: 5, Deaths: 9, FactionsJoined: 3},
	})
	for key, want := range map[string]string{"mountaineer": "b", "herald": "a", "ill-fated": "b", "fickle": "b"} {
		if s := standing(t, ss, key); s.Champion == nil || s.Champion.UID != want {
			t.Errorf("%s champion = %+v, want %s", key, s.Champion, want)
		}
	}
	// One faction is loyalty: Ann doesn't even qualify as Fickle's runner-up.
	if f := standing(t, ss, "fickle"); f.RunnerUp != nil {
		t.Errorf("fickle runner-up = %+v, want none", f.RunnerUp)
	}
	// Nobody switching factions at all leaves Fickle unclaimed.
	if f := standing(t, Rank([]store.PlayerMetrics{{UID: "a", Name: "Ann", FactionsJoined: 1}}), "fickle"); f.Champion != nil {
		t.Errorf("fickle with no switchers = %+v, want unclaimed", f.Champion)
	}
	// The mocking titles are listed last, so they show beside a name only when nothing else does.
	n := len(Definitions)
	if Definitions[n-2].Key != "ill-fated" || Definitions[n-1].Key != "fickle" {
		t.Errorf("last two accolades are %s, %s", Definitions[n-2].Key, Definitions[n-1].Key)
	}
}

func TestNorthAndSouth(t *testing.T) {
	z := func(v float64) *float64 { return &v }
	ss := Rank([]store.PlayerMetrics{
		{UID: "a", Name: "Ann", NorthmostZ: z(509000), SouthmostZ: z(513000)},
		{UID: "b", Name: "Bo", NorthmostZ: z(511500), SouthmostZ: z(520000)},
	})
	// North is -Z: the lowest Z wins Northerner; the highest wins Southerner.
	if n := standing(t, ss, "northerner"); n.Champion.UID != "a" || n.RunnerUp.UID != "b" {
		t.Errorf("northerner = %+v / %+v", n.Champion, n.RunnerUp)
	}
	if s := standing(t, ss, "southerner"); s.Champion.UID != "b" {
		t.Errorf("southerner = %+v", s.Champion)
	}
}
