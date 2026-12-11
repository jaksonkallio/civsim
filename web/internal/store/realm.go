package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jaksonkallio/realmkeeper/web/internal/ingest"
)

// realmScheduleJSON is how a schedule is kept in realm_schedules.schedules.
type realmScheduleJSON struct {
	DaysOfWeek      []string `json:"days_of_week"` // "MON".."SUN"
	DaysOfMonth     []int    `json:"days_of_month"`
	At              string   `json:"at"` // 24-hour local time, "19:00"
	DurationMinutes int      `json:"duration_minutes"`
	Description     string   `json:"description"`
}

// queueRealm stores a realm_schedule report, unless a newer one is already stored. The sessions
// and name follow only when this report is the one stored, which the statements check by its
// reported_at.
func queueRealm(batch *pgx.Batch, worldID string, r *ingest.RealmReport) error {
	schedules := make([]realmScheduleJSON, 0, len(r.Schedules))
	for _, s := range r.Schedules {
		schedules = append(schedules, realmScheduleJSON(s))
	}
	raw, err := json.Marshal(schedules)
	if err != nil {
		return fmt.Errorf("encoding realm schedules: %w", err)
	}
	batch.Queue(`
		INSERT INTO realm_schedules (world_id, reported_at, enforced, time_zone, starts_at, ends_at, schedules)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (world_id) DO UPDATE SET
			reported_at = excluded.reported_at, enforced = excluded.enforced, time_zone = excluded.time_zone,
			starts_at = excluded.starts_at, ends_at = excluded.ends_at, schedules = excluded.schedules
		WHERE excluded.reported_at > realm_schedules.reported_at`,
		worldID, r.ReportedAt, r.Enforced, nullIfEmpty(r.TimeZone), r.StartsAt, r.EndsAt, raw)

	const current = `EXISTS (SELECT 1 FROM realm_schedules r WHERE r.world_id = $1 AND r.reported_at = $2)`

	// The running and coming sessions are replaced by the report's; past ones stay as history.
	batch.Queue(`DELETE FROM realm_sessions s WHERE s.world_id = $1 AND (s.ends_at IS NULL OR s.ends_at > $2) AND `+current,
		worldID, r.ReportedAt)
	starts := make([]time.Time, len(r.Sessions))
	ends := make([]*time.Time, len(r.Sessions))
	for i, s := range r.Sessions {
		starts[i], ends[i] = s.StartsAt, s.EndsAt
	}
	batch.Queue(`
		INSERT INTO realm_sessions (world_id, starts_at, ends_at)
		SELECT $1, u.starts_at, u.ends_at FROM unnest($3::timestamptz[], $4::timestamptz[]) AS u(starts_at, ends_at)
		WHERE `+current+`
		ON CONFLICT (world_id, starts_at) DO UPDATE SET ends_at = excluded.ends_at`,
		worldID, r.ReportedAt, starts, ends)

	// The realm's name is the playthrough's label. An empty name leaves the label alone, so one
	// set by hand survives a mod with no name configured.
	if r.Name != "" {
		batch.Queue(`UPDATE worlds SET label = $3 WHERE world_id = $1 AND `+current, worldID, r.ReportedAt, r.Name)
	}
	return nil
}

// RealmSchedule is a world's latest reported schedule, for display.
type RealmSchedule struct {
	ReportedAt time.Time
	Enforced   bool
	TimeZone   string // may be empty
	StartsAt   *time.Time
	EndsAt     *time.Time
	Schedules  []RealmScheduleEntry
	// Sessions are every session stored, past and coming, earliest first.
	Sessions []RealmSession
}

type RealmScheduleEntry struct {
	Duration    time.Duration
	Description string
}

type RealmSession struct {
	StartsAt time.Time
	EndsAt   *time.Time // nil: open-ended
}

// GetRealmSchedule returns the world's schedule; ok is false if the mod never reported one.
func (s *Store) GetRealmSchedule(ctx context.Context, worldID string) (rs RealmSchedule, ok bool, err error) {
	var raw []byte
	var zone *string
	err = s.pool.QueryRow(ctx, `
		SELECT reported_at, enforced, time_zone, starts_at, ends_at, schedules FROM realm_schedules WHERE world_id = $1`,
		worldID).Scan(&rs.ReportedAt, &rs.Enforced, &zone, &rs.StartsAt, &rs.EndsAt, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return RealmSchedule{}, false, nil
	}
	if err != nil {
		return RealmSchedule{}, false, fmt.Errorf("getting realm schedule: %w", err)
	}
	if zone != nil {
		rs.TimeZone = *zone
	}
	var schedules []realmScheduleJSON
	if err := json.Unmarshal(raw, &schedules); err != nil {
		return RealmSchedule{}, false, fmt.Errorf("decoding realm schedules: %w", err)
	}
	for _, sc := range schedules {
		rs.Schedules = append(rs.Schedules, RealmScheduleEntry{
			Duration: time.Duration(sc.DurationMinutes) * time.Minute, Description: sc.Description,
		})
	}

	rows, err := s.pool.Query(ctx, `SELECT starts_at, ends_at FROM realm_sessions WHERE world_id = $1 ORDER BY starts_at`, worldID)
	if err != nil {
		return RealmSchedule{}, false, fmt.Errorf("listing realm sessions: %w", err)
	}
	rs.Sessions, err = pgx.CollectRows(rows, pgx.RowToStructByPos[RealmSession])
	if err != nil {
		return RealmSchedule{}, false, fmt.Errorf("listing realm sessions: %w", err)
	}
	return rs, true, nil
}
