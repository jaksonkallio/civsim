// Package chronicle writes each world's Chronicle: its notable moments, from the realm's founding
// to every death, faction and title that changes hands.
//
// The Chronicle is a projection of the stats already stored, never a record of its own. Each
// entry is derived from source rows under a deterministic key, and titles are decided by
// replaying the standings at fixed checkpoints, so deleting every entry and projecting again
// rebuilds the same Chronicle. Changing how entries are derived only needs Version bumped: each
// world is then rebuilt from its history on startup.
package chronicle

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/accolades"
	"github.com/jaksonkallio/civilization-simulator/web/internal/store"
)

// Version is the projection logic's version. Bump it whenever a change would derive different
// entries from the same history; every world's Chronicle is then rebuilt.
const Version = 1

// Entry kinds.
const (
	KindWorldBegun      = "world_begun"
	KindArrived         = "arrived"
	KindDied            = "died"  // Detail says how (a Death* value); Subject is the creature, if one
	KindSlain           = "slain" // by another player, the entry's other player
	KindFactionFounded  = "faction_founded"
	KindFactionJoined   = "faction_joined"
	KindAccoladeClaimed = "accolade_claimed" // Subject is the accolade; the other player lost it
	KindMilestone       = "milestone"        // Subject is store.Milestone*; Value the threshold
)

// Kinds lists every entry kind.
var Kinds = []string{
	KindWorldBegun, KindArrived, KindDied, KindSlain, KindFactionFounded, KindFactionJoined,
	KindAccoladeClaimed, KindMilestone,
}

// How a player died (Detail of KindDied).
const (
	DeathCreature = "creature"
	DeathFall     = "fall"
	DeathDrown    = "drown"
	DeathFire     = "fire"
	DeathHunger   = "hunger"
	DeathPoison   = "poison"
	DeathOwnHand  = "own-hand" // /kill
	DeathOther    = "other"    // Subject is the game's damage source, if any
)

// Thresholds are the milestones worth chronicling.
var Thresholds = store.MilestoneThresholds{
	Hours:        []int64{10, 25, 50, 100, 250, 500, 1000},
	BlocksPlaced: []int64{1000, 10000, 50000, 100000, 500000},
}

const (
	// CheckpointEvery is how often the standings are replayed to see whether a title changed
	// hands. Checkpoints are aligned to the clock, so a rebuild replays exactly the same ones.
	CheckpointEvery = 10 * time.Minute
	// Settle is how long after a checkpoint it is replayed: the mod retries batches that failed,
	// and stats arriving late would otherwise be missed by a checkpoint already replayed.
	Settle = 2 * time.Minute
	// RivalryQuiet keeps two players trading a title back and forth from filling the Chronicle:
	// once one has taken a title from the other, their further exchanges of it go untold for
	// this long.
	RivalryQuiet = 6 * time.Hour

	// tick is how often the projector looks for new facts in worlds with recent activity.
	tick = 3 * time.Second
)

// Store is what the projector reads and writes. Implemented by store.Store.
type Store interface {
	ListWorlds(ctx context.Context) ([]store.World, error)
	GetChronicleProgress(ctx context.Context, worldID string) (store.ChronicleProgress, bool, error)
	ResetChronicle(ctx context.Context, worldID string, version int) error
	UnchronicledFacts(ctx context.Context, worldID string, t store.MilestoneThresholds) (store.ChronicleFacts, error)
	AddChronicleEntries(ctx context.Context, worldID string, entries []store.ChronicleEntry) ([]string, error)
	ChronicleCheckpoints(ctx context.Context, worldID string, after *time.Time, until time.Time, every time.Duration) ([]time.Time, error)
	CommitAccoladeCheckpoint(ctx context.Context, worldID string, version int, at time.Time, entries []store.ChronicleEntry) ([]string, error)
	RivalryToldSince(ctx context.Context, worldID, kind, subject, a, b string, since time.Time) (bool, error)
	AccoladeMetricsAsOf(ctx context.Context, worldID string, q store.MetricsQuery, asOf *time.Time) ([]store.PlayerMetrics, error)
}

// Publisher is told when a world's Chronicle gains entries. Implemented by live.Hub.
type Publisher interface {
	ChronicleChanged(worldID string)
}

// Mirror is told the keys of entries as they are written, to copy them elsewhere (webhooks). It
// isn't told about entries written while a world's Chronicle is being rebuilt: those are history,
// not news. Implemented by webhook.Sender.
type Mirror interface {
	ChronicleAdded(worldID string, keys []string)
}

// Projector keeps every world's Chronicle up to date. Ingest tells it which worlds changed
// (it implements ingest.Notifier); Run does the work on its own goroutine.
type Projector struct {
	store  Store
	pub    Publisher
	mirror Mirror
	log    *slog.Logger
	now    func() time.Time

	mu      sync.Mutex
	changed map[string]time.Time // world -> when stats last arrived

	// champions is each world's title holders as of its last replayed checkpoint, by accolade
	// key. Only Run's goroutine touches it.
	champions map[string]map[string]string
}

// NewProjector makes a projector. pub and mirror may be nil.
func NewProjector(st Store, pub Publisher, mirror Mirror, log *slog.Logger) *Projector {
	return &Projector{store: st, pub: pub, mirror: mirror, log: log, now: time.Now, changed: map[string]time.Time{}, champions: map[string]map[string]string{}}
}

// PlayersChanged implements ingest.Notifier: it marks the world for projection. It never blocks.
func (p *Projector) PlayersChanged(worldID string, _ []string) {
	p.mu.Lock()
	p.changed[worldID] = p.now()
	p.mu.Unlock()
}

// Run projects every world once, then keeps projecting worlds as their stats change, until ctx
// ends. Errors are logged and retried on the next tick: the projection can always catch up.
func (p *Projector) Run(ctx context.Context) {
	worlds, err := p.store.ListWorlds(ctx)
	if err != nil {
		p.log.Error("chronicle: listing worlds", "err", err)
	}
	for _, w := range worlds {
		p.projectWorld(ctx, w.WorldID)
	}

	t := time.NewTicker(tick)
	defer t.Stop()
	projected := map[string]time.Time{} // world -> when it was last projected
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := p.now()
		p.mu.Lock()
		var due []string
		for worldID, at := range p.changed {
			switch {
			case at.After(projected[worldID]):
				due = append(due, worldID) // new stats
			case now.Sub(at) < CheckpointEvery+Settle+tick && now.Sub(projected[worldID]) >= time.Minute:
				due = append(due, worldID) // a checkpoint covering recent stats may now be settled
			case now.Sub(at) >= CheckpointEvery+Settle+tick:
				delete(p.changed, worldID) // quiet: every checkpoint with its stats has been replayed
			}
		}
		p.mu.Unlock()
		for _, worldID := range due {
			projected[worldID] = now
			p.projectWorld(ctx, worldID)
		}
	}
}

// projectWorld brings one world's Chronicle up to date.
func (p *Projector) projectWorld(ctx context.Context, worldID string) {
	added, rebuilt, err := p.project(ctx, worldID)
	if err != nil && ctx.Err() == nil {
		p.log.Error("chronicle: projecting", "world_id", worldID, "err", err)
	}
	if len(added) == 0 {
		return
	}
	if p.pub != nil {
		p.pub.ChronicleChanged(worldID)
	}
	if p.mirror != nil && !rebuilt {
		p.mirror.ChronicleAdded(worldID, added)
	}
}

// project brings a world's Chronicle up to date, returning the keys of the entries it added.
// rebuilt is true when it started the world's Chronicle over, so everything added is history.
func (p *Projector) project(ctx context.Context, worldID string) (added []string, rebuilt bool, err error) {
	progress, ok, err := p.store.GetChronicleProgress(ctx, worldID)
	if err != nil {
		return nil, false, err
	}
	if !ok || progress.Version != Version {
		rebuilt = true
		if ok {
			p.log.Info("chronicle: rebuilding for a new projection version", "world_id", worldID, "from", progress.Version, "to", Version)
		}
		if err := p.store.ResetChronicle(ctx, worldID, Version); err != nil {
			return nil, rebuilt, err
		}
		progress = store.ChronicleProgress{Version: Version}
		delete(p.champions, worldID)
	}

	facts, err := p.store.UnchronicledFacts(ctx, worldID, Thresholds)
	if err != nil {
		return nil, rebuilt, err
	}
	added, err = p.store.AddChronicleEntries(ctx, worldID, FromFacts(facts))
	if err != nil {
		return added, rebuilt, err
	}

	titles, err := p.replayAccolades(ctx, worldID, progress.AccoladesThrough)
	return append(added, titles...), rebuilt, err
}

// replayAccolades decides the standings at each settled checkpoint since through, chronicling
// every title that changed hands. It returns the keys of the entries it added.
func (p *Projector) replayAccolades(ctx context.Context, worldID string, through *time.Time) ([]string, error) {
	checkpoints, err := p.store.ChronicleCheckpoints(ctx, worldID, through, p.now().Add(-Settle), CheckpointEvery)
	if err != nil || len(checkpoints) == 0 {
		return nil, err
	}
	champions, ok := p.champions[worldID]
	if !ok {
		// After a restart: who held what at the last replayed checkpoint.
		champions = map[string]string{}
		if through != nil {
			standings, err := p.standings(ctx, worldID, *through)
			if err != nil {
				return nil, err
			}
			for _, s := range standings {
				if s.Champion != nil {
					champions[s.Key] = s.Champion.UID
				}
			}
		}
		p.champions[worldID] = champions
	}

	if len(checkpoints) > 50 {
		p.log.Info("chronicle: replaying title history", "world_id", worldID, "checkpoints", len(checkpoints))
	}
	var added []string
	for _, cp := range checkpoints {
		standings, err := p.standings(ctx, worldID, cp)
		if err != nil {
			return added, err
		}
		var entries []store.ChronicleEntry
		for _, s := range standings {
			if s.Champion == nil || s.Champion.UID == champions[s.Key] {
				continue
			}
			prev := champions[s.Key]
			champions[s.Key] = s.Champion.UID
			if prev != "" {
				told, err := p.store.RivalryToldSince(ctx, worldID, KindAccoladeClaimed, s.Key, s.Champion.UID, prev, cp.Add(-RivalryQuiet))
				if err != nil {
					delete(p.champions, worldID) // the in-memory holders are ahead of what's stored
					return added, err
				}
				if told {
					continue
				}
			}
			v := s.Champion.Value
			entries = append(entries, store.ChronicleEntry{
				Key:  "accolade:" + s.Key + ":" + strconv.FormatInt(cp.Unix(), 10),
				Kind: KindAccoladeClaimed, At: cp, PlayerUID: s.Champion.UID, OtherPlayerUID: prev,
				Subject: s.Key, Value: &v,
			})
		}
		n, err := p.store.CommitAccoladeCheckpoint(ctx, worldID, Version, cp, entries)
		if err != nil {
			delete(p.champions, worldID)
			return added, err
		}
		added = append(added, n...)
	}
	return added, nil
}

func (p *Projector) standings(ctx context.Context, worldID string, asOf time.Time) ([]accolades.Standing, error) {
	metrics, err := p.store.AccoladeMetricsAsOf(ctx, worldID, accolades.Query, &asOf)
	if err != nil {
		return nil, err
	}
	return accolades.Rank(metrics), nil
}

// FromFacts derives the entries for newly found source facts.
func FromFacts(f store.ChronicleFacts) []store.ChronicleEntry {
	var out []store.ChronicleEntry
	if f.WorldBegun != nil {
		out = append(out, store.ChronicleEntry{Key: f.WorldBegun.Key, Kind: KindWorldBegun, At: f.WorldBegun.At})
	}
	for _, a := range f.Arrivals {
		out = append(out, store.ChronicleEntry{Key: a.Key, Kind: KindArrived, At: a.At, PlayerUID: a.PlayerUID})
	}
	for _, d := range f.Deaths {
		out = append(out, deathEntry(d))
	}
	for _, m := range f.Memberships {
		kind := KindFactionJoined
		if m.Founder {
			kind = KindFactionFounded
		}
		group := m.GroupUID
		out = append(out, store.ChronicleEntry{Key: m.Key, Kind: kind, At: m.At, PlayerUID: m.PlayerUID, GroupUID: &group})
	}
	for _, m := range f.Milestones {
		v := float64(m.Threshold)
		out = append(out, store.ChronicleEntry{Key: m.Key, Kind: KindMilestone, At: m.At, PlayerUID: m.PlayerUID, Subject: m.Kind, Value: &v})
	}
	return out
}

// deathEntry says how a player died: slain by another player, killed by a creature, or one of
// the game's other damage sources.
func deathEntry(d store.ChronicleDeath) store.ChronicleEntry {
	e := store.ChronicleEntry{Key: d.Key, Kind: KindDied, At: d.At, PlayerUID: d.PlayerUID}
	switch {
	case d.KillerPlayerUID != "" && d.KillerPlayerUID != d.PlayerUID:
		e.Kind, e.OtherPlayerUID = KindSlain, d.KillerPlayerUID
		return e
	case d.KillerEntityCode != "" && d.KillerEntityCode != "game:player":
		e.Detail, e.Subject = DeathCreature, d.KillerEntityCode
		return e
	}
	switch d.DamageSource {
	case "Fall":
		e.Detail = DeathFall
	case "Drown":
		e.Detail = DeathDrown
	case "Suicide":
		e.Detail = DeathOwnHand
	}
	if e.Detail == "" {
		switch d.DamageType {
		case "Fire":
			e.Detail = DeathFire
		case "Hunger":
			e.Detail = DeathHunger
		case "Poison":
			e.Detail = DeathPoison
		default:
			e.Detail, e.Subject = DeathOther, d.DamageSource
		}
	}
	return e
}
