// Package ingest turns batches of mod events into rows for the stats store, and serves the HTTP
// endpoint the mod POSTs to.
package ingest

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jaksonkallio/realmkeeper/web/internal/factions"
)

// Stats come in three shapes:
//
//   - Counters: high-volume things a player does constantly (breaking blocks, killing creatures).
//     Only the count per minute survives, in player_action_counts.
//   - Discrete events: rarer and important enough to keep every occurrence at full fidelity, one
//     table per type (deaths, joins, ...).
//   - Gauges: periodically sampled state (player_snapshot), kept as a full timeseries.
//
// The mapping from event type to shape lives in Build.

// CounterBucket is the width of a counter bucket. It matches SnapshotBucket so counters and player
// state line up on the same timeline. Rows exist only for minutes with activity, so this costs
// little, and coarser views are a date_trunc away.
const CounterBucket = time.Minute

// SnapshotBucket is the resolution player_snapshots are stored at: the latest sample per player
// per bucket is kept. The mod samples more often (every 5s by default) for live views; history
// doesn't need that resolution.
const SnapshotBucket = time.Minute

// Counter actions. These are the values of player_action_counts.action.
const (
	ActionBlockBroken    = "block_broken"
	ActionBlockPlaced    = "block_placed"
	ActionCreatureKilled = "creature_killed"
	ActionChatMessage    = "chat_message"
)

// CounterKey identifies one row of player_action_counts. Subject narrows the action (the block
// or creature code) so leaderboards like "most wolves killed" are possible; summing over subject
// gives the plain per-action count.
type CounterKey struct {
	PlayerUID string
	Action    string
	Subject   string
	Bucket    time.Time
}

// Base holds the columns every discrete and gauge row shares.
type Base struct {
	EventID       string
	OccurredAt    time.Time
	GameTotalDays *float64
	Position      *Position
}

type Join struct {
	Base
	PlayerUID string
	Role      string
}

type Leave struct {
	Base
	PlayerUID      string
	Reason         string
	SessionSeconds *float64
}

type Death struct {
	Base
	PlayerUID        string
	DamageSource     string
	DamageType       string
	PvP              bool
	KillerPlayerUID  string // empty unless killed by a player
	KillerEntityCode string
	SourceEntityCode string
}

type Respawn struct {
	Base
	PlayerUID string
}

type Lifecycle struct {
	Base
	Kind        string // "start" or "stop"
	GameVersion string
}

type Snapshot struct {
	Base
	PlayerUID  string
	Bucket     time.Time // OccurredAt truncated to SnapshotBucket
	GameMode   string
	Health     *float64
	MaxHealth  *float64
	Saturation *float64
}

// WorldInfo carries descriptive fields from server_start, used to fill in the worlds row.
type WorldInfo struct {
	WorldName   string
	Seed        *int64
	GameVersion string
	// The default spawn, where the in-game HUD's coordinates are measured from; nil if not sent.
	SpawnX, SpawnZ *float64
}

// RealmReport is the realm's schedule as last reported in a batch. It replaces what is stored, provided it is newer.
type RealmReport struct {
	// ReportedAt is truncated to the microsecond, Postgres' precision, so the store can compare it with what it saved.
	ReportedAt time.Time
	Name       string
	Enforced   bool
	TimeZone   string
	StartsAt   *time.Time
	EndsAt     *time.Time
	Schedules  []RealmScheduleEntry
	// Sessions are the coming sessions with a known start, earliest first.
	Sessions []RealmSession
}

type RealmScheduleEntry struct {
	DaysOfWeek      []string
	DaysOfMonth     []int
	At              string
	DurationMinutes int
	Description     string
}

type RealmSession struct {
	StartsAt time.Time
	EndsAt   *time.Time // nil: open-ended
}

// GroupMembership is one group a player belongs to. Groups are Vintage Story's player groups,
// shown on the site as factions.
type GroupMembership struct {
	GroupUID int
	Name     string
	Level    string // "owner", "op" or "member"
	Style    GroupStyle
}

// GroupStyle is a faction's heraldry as the mod reports it: palette and crest names, which the
// site resolves (unknown names are ignored there), and a motto.
type GroupStyle struct {
	PrimaryColor   string
	SecondaryColor string
	Crest          string
	Motto          string
}

// GroupState is a player's complete group membership as of one snapshot. It replaces whatever
// was stored before, provided it is newer.
type GroupState struct {
	ObservedAt time.Time
	Groups     []GroupMembership
}

// PlayerSeen is the latest sighting of a player in the batch.
type PlayerSeen struct {
	Name      string
	FirstSeen time.Time
	LastSeen  time.Time
	// FirstJoinedAt is set when the batch holds this player's player_first_join for the world.
	FirstJoinedAt *time.Time
}

// Plan is everything one batch writes, already aggregated.
type Plan struct {
	World    *WorldInfo
	Players  map[string]PlayerSeen // by player uid
	Counters map[CounterKey]int64

	Joins     []Join
	Leaves    []Leave
	Deaths    []Death
	Respawns  []Respawn
	Lifecycle []Lifecycle
	// Snapshots holds at most one sample per player per SnapshotBucket: the latest in the batch.
	Snapshots []Snapshot
	snapIdx   map[snapshotKey]int

	// Groups holds each player's latest group membership in the batch, by player uid. Only
	// snapshots that carry a groups field contribute.
	Groups map[string]GroupState

	// Realm is the latest realm_schedule in the batch, if any.
	Realm *RealmReport

	// Skipped counts events that were not stored: unknown types (likely a newer mod) or events
	// missing data they need. Keyed by "type: reason".
	Skipped map[string]int
}

// Build classifies events into a Plan. It never fails: an event it cannot use is counted in
// Skipped and the rest are kept.
func Build(events []Event) *Plan {
	p := &Plan{
		Players:  map[string]PlayerSeen{},
		Counters: map[CounterKey]int64{},
		Skipped:  map[string]int{},
		snapIdx:  map[snapshotKey]int{},
		Groups:   map[string]GroupState{},
	}
	for i := range events {
		if err := p.add(&events[i]); err != nil {
			p.Skipped[fmt.Sprintf("%s: %v", events[i].Type, err)]++
		}
	}
	return p
}

func (p *Plan) add(e *Event) error {
	base := Base{EventID: e.ID, OccurredAt: e.OccurredAt.UTC(), Position: e.Position}
	if e.GameTime != nil {
		days := e.GameTime.TotalDays
		base.GameTotalDays = &days
	}

	// Server-level events have no player.
	switch e.Type {
	case TypeServerStart:
		var d ServerStartData
		if err := e.DecodeData(&d); err != nil {
			return err
		}
		p.World = &WorldInfo{WorldName: d.WorldName, Seed: d.Seed, GameVersion: d.GameVersion}
		if d.DefaultSpawn != nil {
			x, z := d.DefaultSpawn.X, d.DefaultSpawn.Z
			p.World.SpawnX, p.World.SpawnZ = &x, &z
		}
		p.Lifecycle = append(p.Lifecycle, Lifecycle{Base: base, Kind: "start", GameVersion: d.GameVersion})
		return nil
	case TypeServerStop:
		p.Lifecycle = append(p.Lifecycle, Lifecycle{Base: base, Kind: "stop"})
		return nil
	case TypeRealmSchedule:
		var d RealmScheduleData
		if err := e.DecodeData(&d); err != nil {
			return err
		}
		p.setRealm(base.OccurredAt, d)
		return nil
	}

	if !isKnownPlayerType(e.Type) {
		return fmt.Errorf("unknown event type")
	}
	if e.Player == nil || e.Player.UID == "" {
		return fmt.Errorf("missing player")
	}
	uid := e.Player.UID
	p.seePlayer(e.Player, base.OccurredAt)

	switch e.Type {
	case TypePlayerFirstJoin:
		seen := p.Players[uid]
		t := base.OccurredAt
		seen.FirstJoinedAt = &t
		p.Players[uid] = seen

	case TypePlayerJoin:
		var d PlayerJoinData
		if err := e.DecodeData(&d); err != nil {
			return err
		}
		p.Joins = append(p.Joins, Join{Base: base, PlayerUID: uid, Role: d.Role})

	case TypePlayerLeave:
		var d PlayerLeaveData
		if err := e.DecodeData(&d); err != nil {
			return err
		}
		p.Leaves = append(p.Leaves, Leave{Base: base, PlayerUID: uid, Reason: d.Reason, SessionSeconds: d.SessionSeconds})

	case TypePlayerRespawn:
		p.Respawns = append(p.Respawns, Respawn{Base: base, PlayerUID: uid})

	case TypePlayerDeath:
		var d PlayerDeathData
		if err := e.DecodeData(&d); err != nil {
			return err
		}
		death := Death{
			Base: base, PlayerUID: uid,
			DamageSource: d.DamageSource, DamageType: d.DamageType, PvP: d.PvP,
			KillerEntityCode: d.KillerEntityCode, SourceEntityCode: d.SourceEntityCode,
		}
		if d.KillerPlayer != nil && d.KillerPlayer.UID != "" {
			death.KillerPlayerUID = d.KillerPlayer.UID
			// The killer needs a players row for the foreign key, and was online at that moment,
			// so this counts as a genuine sighting of them in this world.
			p.seePlayer(d.KillerPlayer, base.OccurredAt)
		}
		p.Deaths = append(p.Deaths, death)

	case TypePlayerSnapshot:
		var d PlayerSnapshotData
		if err := e.DecodeData(&d); err != nil {
			return err
		}
		p.addSnapshot(Snapshot{
			Base: base, PlayerUID: uid, Bucket: base.OccurredAt.Truncate(SnapshotBucket),
			GameMode: d.GameMode, Health: d.Health, MaxHealth: d.MaxHealth, Saturation: d.Saturation,
		})
		if d.Groups != nil {
			p.setGroups(uid, base.OccurredAt, *d.Groups)
		}

	case TypeBlockBroken:
		var d BlockBrokenData
		if err := e.DecodeData(&d); err != nil {
			return err
		}
		p.count(uid, ActionBlockBroken, d.BlockCode, base.OccurredAt)

	case TypeBlockPlaced:
		var d BlockPlacedData
		if err := e.DecodeData(&d); err != nil {
			return err
		}
		p.count(uid, ActionBlockPlaced, d.BlockCode, base.OccurredAt)

	case TypeCreatureKilled:
		var d CreatureKilledData
		if err := e.DecodeData(&d); err != nil {
			return err
		}
		p.count(uid, ActionCreatureKilled, d.EntityCode, base.OccurredAt)

	case TypeChatMessage:
		// Message text (when the mod sends it) is deliberately not stored; only the count.
		p.count(uid, ActionChatMessage, "", base.OccurredAt)
	}
	return nil
}

func isKnownPlayerType(t string) bool {
	switch t {
	case TypePlayerFirstJoin, TypePlayerJoin, TypePlayerLeave, TypePlayerRespawn,
		TypePlayerDeath, TypePlayerSnapshot, TypeBlockBroken, TypeBlockPlaced,
		TypeCreatureKilled, TypeChatMessage:
		return true
	}
	return false
}

func (p *Plan) seePlayer(pl *Player, at time.Time) {
	seen, ok := p.Players[pl.UID]
	if !ok || at.Before(seen.FirstSeen) {
		seen.FirstSeen = at
	}
	if !ok || !at.Before(seen.LastSeen) {
		seen.Name = pl.Name
		seen.LastSeen = at
	}
	p.Players[pl.UID] = seen
}

type snapshotKey struct {
	PlayerUID string
	Bucket    time.Time
}

// addSnapshot keeps only the latest sample per player per bucket. The store applies the same rule
// against rows from earlier batches.
func (p *Plan) addSnapshot(s Snapshot) {
	k := snapshotKey{s.PlayerUID, s.Bucket}
	if i, ok := p.snapIdx[k]; ok {
		if s.OccurredAt.After(p.Snapshots[i].OccurredAt) {
			p.Snapshots[i] = s
		}
		return
	}
	p.snapIdx[k] = len(p.Snapshots)
	p.Snapshots = append(p.Snapshots, s)
}

// setGroups records a player's membership from a snapshot, keeping the newest in the batch.
func (p *Plan) setGroups(uid string, at time.Time, groups []SnapshotGroup) {
	if cur, ok := p.Groups[uid]; ok && !at.After(cur.ObservedAt) {
		return
	}
	state := GroupState{ObservedAt: at, Groups: []GroupMembership{}}
	seen := map[int]bool{}
	for _, g := range groups {
		switch g.Level {
		case "owner", "op", "member":
		default:
			continue // not a real membership (or a level this service doesn't know)
		}
		if seen[g.UID] {
			continue
		}
		seen[g.UID] = true
		state.Groups = append(state.Groups, GroupMembership{GroupUID: g.UID, Name: g.Name, Level: g.Level, Style: GroupStyle{
			PrimaryColor: g.PrimaryColor, SecondaryColor: g.SecondaryColor, Crest: g.Crest, Motto: factions.CleanMotto(g.Motto),
		}})
	}
	p.Groups[uid] = state
}

// SortedGroupPlayerUIDs returns the uids with a group state, in a stable order (see
// SortedPlayerUIDs).
func (p *Plan) SortedGroupPlayerUIDs() []string {
	uids := make([]string, 0, len(p.Groups))
	for uid := range p.Groups {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	return uids
}

func (p *Plan) count(uid, action, subject string, at time.Time) {
	p.Counters[CounterKey{PlayerUID: uid, Action: action, Subject: subject, Bucket: at.Truncate(CounterBucket)}]++
}

// SortedPlayerUIDs returns player uids in a stable order. Concurrent batches upsert rows in the
// same order so they can't deadlock on each other.
func (p *Plan) SortedPlayerUIDs() []string {
	uids := make([]string, 0, len(p.Players))
	for uid := range p.Players {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	return uids
}

// SortedCounterKeys returns counter keys in a stable order, for the same reason.
func (p *Plan) SortedCounterKeys() []CounterKey {
	keys := make([]CounterKey, 0, len(p.Counters))
	for k := range p.Counters {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.PlayerUID != b.PlayerUID {
			return a.PlayerUID < b.PlayerUID
		}
		if a.Action != b.Action {
			return a.Action < b.Action
		}
		if a.Subject != b.Subject {
			return a.Subject < b.Subject
		}
		return a.Bucket.Before(b.Bucket)
	})
	return keys
}

// Stored is how many events the plan writes somewhere (everything not skipped).
func (p *Plan) Stored(total int) int {
	skipped := 0
	for _, n := range p.Skipped {
		skipped += n
	}
	return total - skipped
}

// setRealm keeps the newest realm_schedule in the batch.
func (p *Plan) setRealm(at time.Time, d RealmScheduleData) {
	at = at.Truncate(time.Microsecond)
	if p.Realm != nil && !at.After(p.Realm.ReportedAt) {
		return
	}
	r := &RealmReport{
		ReportedAt: at, Name: strings.TrimSpace(d.Realm), Enforced: d.Enforced, TimeZone: d.TimeZone,
		StartsAt: utcPtr(d.StartsAt), EndsAt: utcPtr(d.EndsAt),
		Schedules: []RealmScheduleEntry{}, Sessions: []RealmSession{},
	}
	for _, s := range d.Schedules {
		r.Schedules = append(r.Schedules, RealmScheduleEntry{DaysOfWeek: s.DaysOfWeek, DaysOfMonth: s.DaysOfMonth, At: s.At, DurationMinutes: s.DurationMinutes, Description: s.Description})
	}
	seen := map[time.Time]bool{}
	for _, s := range d.Sessions {
		// A session with no start is the open-ended stretch of a realm with no Start bound: the
		// realm's bounds already say it.
		if s.StartsAt == nil || (s.EndsAt != nil && !s.EndsAt.After(*s.StartsAt)) {
			continue
		}
		start := s.StartsAt.UTC().Truncate(time.Microsecond)
		if seen[start] {
			continue
		}
		seen[start] = true
		r.Sessions = append(r.Sessions, RealmSession{StartsAt: start, EndsAt: utcPtr(s.EndsAt)})
	}
	sort.Slice(r.Sessions, func(i, j int) bool { return r.Sessions[i].StartsAt.Before(r.Sessions[j].StartsAt) })
	p.Realm = r
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Microsecond)
	return &u
}
