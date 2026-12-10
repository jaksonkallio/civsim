// Package accolades defines the titles bestowed on a world's best players and decides who holds
// them. Every accolade is computed from stats the mod already sends; nothing here needs a new
// game event.
package accolades

import (
	"fmt"
	"sort"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/humanize"

	"github.com/jaksonkallio/civilization-simulator/web/internal/store"
)

// Format says how an accolade's value reads.
type Format int

const (
	Count      Format = iota // a number of things, with Unit
	Distance                 // blocks travelled
	Depth                    // a Y coordinate
	Hours                    // minutes, shown as whole hours
	NorthSouth               // a Z coordinate, shown as blocks north or south of spawn
)

type Definition struct {
	Key         string
	Title       string
	Description string
	Format      Format
	Unit        string // for Count: plural noun
	UnitOne     string // for Count: singular noun
	// Icon is a game-icons.net icon key (see internal/site/icons_gen.go).
	Icon string
	// LowerWins makes the lowest value the best (Delver: the deepest Y).
	LowerWins bool
	// Value extracts the player's score; ok is false when the player hasn't competed at all.
	Value func(store.PlayerMetrics) (v float64, ok bool)
}

// Definitions lists every accolade. Order matters: where a player holds several, the earliest
// here is the one shown beside their name in player lists.
var Definitions = []Definition{
	{Key: "wayfarer", Icon: "compass", Title: "Wayfarer", Description: "Farthest travelled", Format: Distance,
		Value: func(m store.PlayerMetrics) (float64, bool) { return m.TravelBlocks, m.TravelBlocks > 0 }},
	{Key: "builder", Icon: "brick-wall", Title: "Builder", Description: "Most blocks placed and broken", Format: Count, Unit: "blocks", UnitOne: "block",
		Value: positive(func(m store.PlayerMetrics) int64 { return m.BlocksPlaced + m.BlocksBroken })},
	{Key: "ruthless", Icon: "crossed-swords", Title: "Ruthless", Description: "Most adventurers slain", Format: Count, Unit: "adventurers", UnitOne: "adventurer",
		Value: positive(func(m store.PlayerMetrics) int64 { return m.PvPKills })},
	{Key: "hunter", Icon: "bow-arrow", Title: "Hunter", Description: "Most animals slain", Format: Count, Unit: "animals", UnitOne: "animal",
		Value: positive(func(m store.PlayerMetrics) int64 { return m.AnimalsSlain })},
	{Key: "paladin", Icon: "templar-shield", Title: "Paladin", Description: "Most drifters and other monsters slain", Format: Count, Unit: "monsters", UnitOne: "monster",
		Value: positive(func(m store.PlayerMetrics) int64 { return m.MonstersSlain })},
	{Key: "farmer", Icon: "wheat", Title: "Farmer", Description: "Most crops harvested", Format: Count, Unit: "crops", UnitOne: "crop",
		Value: positive(func(m store.PlayerMetrics) int64 { return m.CropsHarvested })},
	{Key: "miner", Icon: "mining", Title: "Miner", Description: "Most ore mined", Format: Count, Unit: "ore", UnitOne: "ore",
		Value: positive(func(m store.PlayerMetrics) int64 { return m.OresMined })},
	{Key: "delver", Icon: "cave-entrance", Title: "Delver", Description: "Deepest descent", Format: Depth, LowerWins: true,
		Value: func(m store.PlayerMetrics) (float64, bool) {
			if m.DeepestY == nil {
				return 0, false
			}
			return *m.DeepestY, true
		}},
	{Key: "mountaineer", Icon: "mountaintop", Title: "Mountaineer", Description: "Highest point reached", Format: Depth,
		Value: func(m store.PlayerMetrics) (float64, bool) {
			if m.HighestY == nil {
				return 0, false
			}
			return *m.HighestY, true
		}},
	// In Vintage Story north is -Z and south is +Z.
	{Key: "northerner", Icon: "polar-star", Title: "Northerner", Description: "Farthest north reached", Format: NorthSouth, LowerWins: true,
		Value: func(m store.PlayerMetrics) (float64, bool) {
			if m.NorthmostZ == nil {
				return 0, false
			}
			return *m.NorthmostZ, true
		}},
	{Key: "southerner", Icon: "sun", Title: "Southerner", Description: "Farthest south reached", Format: NorthSouth,
		Value: func(m store.PlayerMetrics) (float64, bool) {
			if m.SouthmostZ == nil {
				return 0, false
			}
			return *m.SouthmostZ, true
		}},
	{Key: "devoted", Icon: "hourglass", Title: "Devoted", Description: "Most time in the realm", Format: Hours,
		Value: func(m store.PlayerMetrics) (float64, bool) { return float64(m.MinutesPlayed), m.MinutesPlayed > 0 }},
	{Key: "herald", Icon: "trumpet-flag", Title: "Herald", Description: "Most messages sent", Format: Count, Unit: "messages", UnitOne: "message",
		Value: positive(func(m store.PlayerMetrics) int64 { return m.MessagesSent })},

	// Gently mocking titles come last, so they never displace a better one beside a name.
	{Key: "ill-fated", Icon: "tombstone", Title: "Ill-Fated", Description: "Most deaths", Format: Count, Unit: "deaths", UnitOne: "death",
		Value: positive(func(m store.PlayerMetrics) int64 { return m.Deaths })},
	{Key: "fickle", Icon: "windsock", Title: "Fickle", Description: "Most factions joined", Format: Count, Unit: "factions", UnitOne: "faction",
		// Belonging to one faction is loyalty, not fickleness: it takes at least two to compete.
		Value: func(m store.PlayerMetrics) (float64, bool) { return float64(m.FactionsJoined), m.FactionsJoined >= 2 }},
}

func positive(f func(store.PlayerMetrics) int64) func(store.PlayerMetrics) (float64, bool) {
	return func(m store.PlayerMetrics) (float64, bool) {
		v := f(m)
		return float64(v), v > 0
	}
}

// Query is how the store should classify kills and filter travel for these definitions.
var Query = store.MetricsQuery{
	// Vintage Story's hostile creatures. Everything else killable that's alive is an animal.
	MonsterCodes: []string{
		"game:drifter-%", "game:locust-%", "game:bowtorn-%", "game:shiver-%",
		"game:bell-%", "game:eidolon%", "game:erel%",
	},
	// Things a player can "kill" that aren't creatures at all.
	NonCreatureCodes: []string{"game:strawdummy%", "game:armorstand%", "game:boat%", "game:raft%", "game:mechhelper%"},
	// Sprinting on horseback covers well under 1,500 blocks a minute; a longer jump is a teleport.
	MaxStepBlocks: 1500,
	MaxStepGap:    2 * time.Minute,
}

type Holder struct {
	UID   string
	Name  string
	Value float64
}

// Standing is one accolade's current champion and runner-up; either may be nil.
type Standing struct {
	Definition
	Champion *Holder
	RunnerUp *Holder
}

// Rank decides every accolade. A player needs a value to compete (see Definition.Value). Ties go
// to whoever arrived in the world first: a newcomer has to beat the record, not match it.
func Rank(players []store.PlayerMetrics) []Standing {
	out := make([]Standing, len(Definitions))
	for i, def := range Definitions {
		type entry struct {
			h     Holder
			first time.Time
		}
		var entries []entry
		for _, p := range players {
			if v, ok := def.Value(p); ok {
				entries = append(entries, entry{Holder{UID: p.UID, Name: p.Name, Value: v}, p.FirstSeenAt})
			}
		}
		sort.SliceStable(entries, func(a, b int) bool {
			x, y := entries[a], entries[b]
			if x.h.Value != y.h.Value {
				if def.LowerWins {
					return x.h.Value < y.h.Value
				}
				return x.h.Value > y.h.Value
			}
			if !x.first.Equal(y.first) {
				return x.first.Before(y.first)
			}
			return x.h.Name < y.h.Name
		})
		out[i] = Standing{Definition: def}
		if len(entries) > 0 {
			out[i].Champion = &entries[0].h
		}
		if len(entries) > 1 {
			out[i].RunnerUp = &entries[1].h
		}
	}
	return out
}

// Held returns the accolades a player is champion of, in definition order (most prominent first).
func Held(standings []Standing, playerUID string) []Definition {
	var held []Definition
	for _, s := range standings {
		if s.Champion != nil && s.Champion.UID == playerUID {
			held = append(held, s.Definition)
		}
	}
	return held
}

// ByKey looks up an accolade's definition by its key.
func ByKey(key string) (Definition, bool) {
	for _, d := range Definitions {
		if d.Key == key {
			return d, true
		}
	}
	return Definition{}, false
}

// FormatValue renders a value in the accolade's terms, e.g. "1,204 blocks" or "312 blocks north".
// spawnZ is the world's spawn, which north and south are measured from; nil if unknown.
func (d Definition) FormatValue(v float64, spawnZ *float64) string {
	switch d.Format {
	case Distance:
		return humanize.Count(int64(v)) + " blocks"
	case NorthSouth:
		return FormatNorthSouth(v, spawnZ)
	case Depth:
		return fmt.Sprintf("Y %d", int64(v))
	case Hours:
		return humanize.Hours(int(v))
	default:
		unit := d.Unit
		if v == 1 {
			unit = d.UnitOne
		}
		return humanize.Count(int64(v)) + " " + unit
	}
}

// FormatNorthSouth describes a Z coordinate the way a player would: how far north (-Z) or south
// (+Z) of spawn it is, since the in-game HUD measures from spawn. Until the world's spawn is known
// (it arrives with server_start) it falls back to the raw coordinate.
func FormatNorthSouth(z float64, spawnZ *float64) string {
	if spawnZ == nil {
		return "Z " + humanize.Count(int64(z))
	}
	offset := int64(z - *spawnZ)
	switch {
	case offset < 0:
		return humanize.Count(-offset) + " blocks north"
	case offset > 0:
		return humanize.Count(offset) + " blocks south"
	default:
		return "at spawn"
	}
}
