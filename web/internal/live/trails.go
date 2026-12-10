package live

import (
	"sync"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/ingest"
)

// TrailPoint is one recorded position of a player.
type TrailPoint struct {
	X, Z      float64
	Dimension int
	At        time.Time
}

// Trails keeps each player's recent positions in memory, at full snapshot resolution (the mod
// samples every 5s; the database keeps only one per minute). It feeds the trails on the realm
// map. Memory only: after a restart trails start empty and refill within Retention.
type Trails struct {
	Retention time.Duration
	now       func() time.Time

	mu      sync.Mutex
	byWorld map[string]map[string][]TrailPoint // world -> player uid -> points, oldest first
}

func NewTrails(retention time.Duration) *Trails {
	return &Trails{Retention: retention, now: time.Now, byWorld: map[string]map[string][]TrailPoint{}}
}

// RecordTrail implements ingest.TrailRecorder. Points arriving out of order, or repeated by a
// retried batch, are ignored: a trail only grows forwards.
func (t *Trails) RecordTrail(worldID string, points []ingest.TrailPoint) {
	t.mu.Lock()
	defer t.mu.Unlock()
	players := t.byWorld[worldID]
	if players == nil {
		players = map[string][]TrailPoint{}
		t.byWorld[worldID] = players
	}
	for _, p := range points {
		trail := players[p.PlayerUID]
		if n := len(trail); n > 0 && !p.At.After(trail[n-1].At) {
			continue
		}
		players[p.PlayerUID] = append(trail, TrailPoint{X: p.X, Z: p.Z, Dimension: p.Dimension, At: p.At})
	}
	t.prune(worldID)
}

// Recent returns each player's points from the last Retention, oldest first. The slices are
// copies, safe to keep.
func (t *Trails) Recent(worldID string) map[string][]TrailPoint {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.prune(worldID)
	out := map[string][]TrailPoint{}
	for uid, trail := range t.byWorld[worldID] {
		out[uid] = append([]TrailPoint(nil), trail...)
	}
	return out
}

// prune drops points older than Retention, and players left with none. Caller holds mu.
func (t *Trails) prune(worldID string) {
	cutoff := t.now().Add(-t.Retention)
	players := t.byWorld[worldID]
	for uid, trail := range players {
		i := 0
		for i < len(trail) && trail[i].At.Before(cutoff) {
			i++
		}
		if i == len(trail) {
			delete(players, uid)
		} else if i > 0 {
			players[uid] = append([]TrailPoint(nil), trail[i:]...)
		}
	}
}
