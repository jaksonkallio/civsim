// The JSON batch format POSTed by the Vintage Story mod. It mirrors the
// contract documented in mod/README.md; keep the two in sync. Only the wire between game server
// and stats server uses these: convert to dedicated types for anything else (storage rows, live
// feeds) rather than reusing them.

package ingest

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// SchemaVersion is the batch schema_version this service understands.
const SchemaVersion = 1

// Event types emitted by the mod.
const (
	TypeServerStart     = "server_start"
	TypeServerStop      = "server_stop"
	TypePlayerFirstJoin = "player_first_join"
	TypePlayerJoin      = "player_join"
	TypePlayerLeave     = "player_leave"
	TypePlayerRespawn   = "player_respawn"
	TypePlayerDeath     = "player_death"
	TypeCreatureKilled  = "creature_killed"
	TypeBlockPlaced     = "block_placed"
	TypeBlockBroken     = "block_broken"
	TypeChatMessage     = "chat_message"
	TypePlayerSnapshot  = "player_snapshot"
	TypeRealmSchedule   = "realm_schedule"
)

type Batch struct {
	SchemaVersion int       `json:"schema_version"`
	ServerID      string    `json:"server_id"`
	WorldID       string    `json:"world_id"`
	ModVersion    string    `json:"mod_version"`
	SentAt        time.Time `json:"sent_at"`
	Events        []Event   `json:"events"`
}

type Event struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	OccurredAt time.Time       `json:"occurred_at"`
	GameTime   *GameTime       `json:"game_time"`
	Player     *Player         `json:"player"`
	Position   *Position       `json:"position"`
	Data       json.RawMessage `json:"data"`
}

type GameTime struct {
	TotalDays float64 `json:"total_days"`
	Year      int     `json:"year"`
	Month     int     `json:"month"`
	DayOfYear int     `json:"day_of_year"`
	HourOfDay float64 `json:"hour_of_day"`
}

type Player struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
}

type Position struct {
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Z         float64 `json:"z"`
	Dimension int     `json:"dimension"`
}

// Validate checks the batch envelope. Problems with individual events are not errors here: the
// mod drops a whole batch on a 4xx, so one bad event must not take the rest down with it.
func (b *Batch) Validate() error {
	if b.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schema_version %d (want %d)", b.SchemaVersion, SchemaVersion)
	}
	if b.ServerID == "" {
		return errors.New("server_id is required")
	}
	if b.WorldID == "" {
		return errors.New("world_id is required")
	}
	return nil
}

// DecodeData unmarshals an event's data object into v. A missing data object leaves v zeroed.
func (e *Event) DecodeData(v any) error {
	if len(e.Data) == 0 || string(e.Data) == "null" {
		return nil
	}
	if err := json.Unmarshal(e.Data, v); err != nil {
		return fmt.Errorf("event %s (%s): bad data: %w", e.ID, e.Type, err)
	}
	return nil
}

// Per-type data payloads.

type ServerStartData struct {
	GameVersion  string    `json:"game_version"`
	WorldName    string    `json:"world_name"`
	Seed         *int64    `json:"seed"`
	MapSize      []int     `json:"map_size"`
	DefaultSpawn *Position `json:"default_spawn"`
}

type PlayerJoinData struct {
	Role string `json:"role"`
}

type PlayerLeaveData struct {
	Reason         string   `json:"reason"`
	SessionSeconds *float64 `json:"session_seconds"`
}

type PlayerDeathData struct {
	DamageSource     string  `json:"damage_source"`
	DamageType       string  `json:"damage_type"`
	PvP              bool    `json:"pvp"`
	KillerEntityCode string  `json:"killer_entity_code"`
	KillerPlayer     *Player `json:"killer_player"`
	SourceEntityCode string  `json:"source_entity_code"`
}

type CreatureKilledData struct {
	EntityCode       string `json:"entity_code"`
	EntityID         int64  `json:"entity_id"`
	DamageSource     string `json:"damage_source"`
	DamageType       string `json:"damage_type"`
	SourceEntityCode string `json:"source_entity_code"`
}

type BlockPlacedData struct {
	BlockCode         string `json:"block_code"`
	ReplacedBlockCode string `json:"replaced_block_code"`
}

type BlockBrokenData struct {
	BlockCode    string `json:"block_code"`
	HeldItemCode string `json:"held_item_code"`
}

type ChatMessageData struct {
	ChannelID int `json:"channel_id"`
	Length    int `json:"length"`
}

type PlayerSnapshotData struct {
	GameMode   string   `json:"game_mode"`
	Health     *float64 `json:"health"`
	MaxHealth  *float64 `json:"max_health"`
	Saturation *float64 `json:"saturation"`
	// Groups is nil when the field is absent (a mod that predates groups), which must not be
	// mistaken for "in no groups" (an empty list).
	Groups *[]SnapshotGroup `json:"groups"`
}

type SnapshotGroup struct {
	UID   int    `json:"uid"`
	Name  string `json:"name"`
	Level string `json:"level"` // "owner", "op" or "member"

	// Heraldry the faction's leader chose with /faction. Colours and crest are names from
	// internal/factions/heraldry.json; all are empty when unset.
	PrimaryColor   string `json:"primary_color"`
	SecondaryColor string `json:"secondary_color"`
	Crest          string `json:"crest"`
	Motto          string `json:"motto"`
}

// RealmScheduleData is the realm's schedule as the mod's config sets it, sent at startup and
// hourly. The mod enforces it; the backend only shows it.
type RealmScheduleData struct {
	Realm     string              `json:"realm"`
	Enforced  bool                `json:"enforced"` // false: no schedule, or an invalid one; the realm is open
	TimeZone  string              `json:"time_zone"`
	StartsAt  *time.Time          `json:"starts_at"`
	EndsAt    *time.Time          `json:"ends_at"`
	Schedules []ScheduleEntryData `json:"schedules"`
	Sessions  []SessionData       `json:"sessions"`
}

type ScheduleEntryData struct {
	DaysOfWeek      []string `json:"days_of_week"` // "MON".."SUN"
	DaysOfMonth     []int    `json:"days_of_month"`
	At              string   `json:"at"` // 24-hour local time, "19:00"
	DurationMinutes int      `json:"duration_minutes"`
	Description     string   `json:"description"`
}

// SessionData is one coming (or running) session, merged and cut to the realm's bounds.
// A nil end is open-ended: a realm bounded only at its start.
type SessionData struct {
	StartsAt *time.Time `json:"starts_at"`
	EndsAt   *time.Time `json:"ends_at"`
}
