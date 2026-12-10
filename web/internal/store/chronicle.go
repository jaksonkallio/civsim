package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// The Chronicle's storage. chronicle_entries is a projection of the stats tables: the queries
// here find source facts not yet chronicled (by their deterministic entry keys), and write the
// entries the chronicle package derives from them. Deleting every entry and projecting again
// gives the same table.

// ChronicleFacts are source facts that have no Chronicle entry yet, each with the entry key it
// will be stored under.
type ChronicleFacts struct {
	WorldBegun  *ChronicleFact // when the world was first seen
	Arrivals    []ChronicleFact
	Deaths      []ChronicleDeath
	Memberships []ChronicleMembership
	Milestones  []ChronicleMilestone
}

type ChronicleFact struct {
	Key       string
	At        time.Time
	PlayerUID string
}

type ChronicleDeath struct {
	ChronicleFact
	KillerPlayerUID  string
	KillerEntityCode string
	DamageSource     string
	DamageType       string
}

type ChronicleMembership struct {
	ChronicleFact
	GroupUID int
	Founder  bool // the faction's first member: they founded it
}

// MilestoneHours and MilestoneBlocksPlaced are the milestone kinds UnchronicledFacts finds.
const (
	MilestoneHours        = "hours"
	MilestoneBlocksPlaced = "placed"
)

type ChronicleMilestone struct {
	ChronicleFact
	Kind      string // MilestoneHours or MilestoneBlocksPlaced
	Threshold int64
}

// MilestoneThresholds are the totals worth a Chronicle entry.
type MilestoneThresholds struct {
	Hours        []int64
	BlocksPlaced []int64
}

// unchronicled filters a fact subquery (with key and at columns) to the keys not yet stored.
const unchronicled = ` NOT EXISTS (SELECT 1 FROM chronicle_entries e WHERE e.world_id = $1 AND e.entry_key = f.key)`

// UnchronicledFacts returns every source fact in the world that has no Chronicle entry yet.
func (s *Store) UnchronicledFacts(ctx context.Context, worldID string, t MilestoneThresholds) (ChronicleFacts, error) {
	var facts ChronicleFacts

	var begun ChronicleFact
	err := s.pool.QueryRow(ctx, `
		SELECT f.key, f.at FROM (SELECT 'world:begun' AS key, first_seen_at AS at FROM worlds WHERE world_id = $1) f
		WHERE`+unchronicled, worldID).Scan(&begun.Key, &begun.At)
	switch {
	case err == nil:
		facts.WorldBegun = &begun
	case !errors.Is(err, pgx.ErrNoRows):
		return facts, fmt.Errorf("chronicle world: %w", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT f.key, f.at, f.player_uid FROM (
			-- first_joined_at is the game's own first join; without it, the first sighting.
			SELECT 'arrived:' || player_uid AS key, coalesce(first_joined_at, first_seen_at) AS at, player_uid
			FROM world_players WHERE world_id = $1
		) f WHERE`+unchronicled, worldID)
	if err != nil {
		return facts, fmt.Errorf("chronicle arrivals: %w", err)
	}
	facts.Arrivals, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ChronicleFact, error) {
		var f ChronicleFact
		err := r.Scan(&f.Key, &f.At, &f.PlayerUID)
		return f, err
	})
	if err != nil {
		return facts, fmt.Errorf("chronicle arrivals: %w", err)
	}

	rows, err = s.pool.Query(ctx, `
		SELECT f.key, f.occurred_at, f.player_uid, coalesce(f.killer_player_uid, ''), coalesce(f.killer_entity_code, ''),
			coalesce(f.damage_source, ''), coalesce(f.damage_type, '')
		FROM (SELECT 'death:' || event_id AS key, * FROM player_deaths WHERE world_id = $1) f
		WHERE`+unchronicled, worldID)
	if err != nil {
		return facts, fmt.Errorf("chronicle deaths: %w", err)
	}
	facts.Deaths, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ChronicleDeath, error) {
		var d ChronicleDeath
		err := r.Scan(&d.Key, &d.At, &d.PlayerUID, &d.KillerPlayerUID, &d.KillerEntityCode, &d.DamageSource, &d.DamageType)
		return d, err
	})
	if err != nil {
		return facts, fmt.Errorf("chronicle deaths: %w", err)
	}

	// A faction's earliest member founded it; everyone after joined. Ties (a faction first seen
	// with several members) go to the lowest uid, so the choice is stable.
	rows, err = s.pool.Query(ctx, `
		SELECT f.key, f.first_seen_at, f.player_uid, f.group_uid, f.founder FROM (
			SELECT CASE WHEN founder THEN 'founded:' || group_uid ELSE 'joined:' || group_uid || ':' || player_uid END AS key, *
			FROM (
				SELECT group_uid, player_uid, first_seen_at,
					row_number() OVER (PARTITION BY group_uid ORDER BY first_seen_at, player_uid) = 1 AS founder
				FROM player_group_history WHERE world_id = $1
			) h
		) f WHERE`+unchronicled, worldID)
	if err != nil {
		return facts, fmt.Errorf("chronicle memberships: %w", err)
	}
	facts.Memberships, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ChronicleMembership, error) {
		var m ChronicleMembership
		err := r.Scan(&m.Key, &m.At, &m.PlayerUID, &m.GroupUID, &m.Founder)
		return m, err
	})
	if err != nil {
		return facts, fmt.Errorf("chronicle memberships: %w", err)
	}

	// Milestones: the minute a running total first reached each threshold. Play time is counted
	// in stored snapshot minutes, like everywhere else on the site.
	rows, err = s.pool.Query(ctx, `
		SELECT f.key, f.at, f.player_uid, f.kind, f.threshold FROM (
			SELECT 'hours:' || player_uid || ':' || threshold AS key, captured_at AS at, player_uid, 'hours' AS kind, threshold
			FROM (
				SELECT player_uid, captured_at, row_number() OVER (PARTITION BY player_uid ORDER BY bucket) AS minutes
				FROM player_snapshots WHERE world_id = $1
			) s JOIN unnest($2::bigint[]) AS threshold ON s.minutes = threshold * 60
			UNION ALL
			SELECT 'placed:' || player_uid || ':' || threshold, bucket, player_uid, 'placed', threshold
			FROM (
				SELECT player_uid, bucket, sum(n) OVER w AS total, sum(n) OVER w - n AS before
				FROM (
					SELECT player_uid, bucket, sum(count) AS n FROM player_action_counts
					WHERE world_id = $1 AND action = 'block_placed' GROUP BY 1, 2
				) c
				WINDOW w AS (PARTITION BY player_uid ORDER BY bucket)
			) c JOIN unnest($3::bigint[]) AS threshold ON c.before < threshold AND c.total >= threshold
		) f WHERE`+unchronicled, worldID, t.Hours, t.BlocksPlaced)
	if err != nil {
		return facts, fmt.Errorf("chronicle milestones: %w", err)
	}
	facts.Milestones, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ChronicleMilestone, error) {
		var m ChronicleMilestone
		err := r.Scan(&m.Key, &m.At, &m.PlayerUID, &m.Kind, &m.Threshold)
		return m, err
	})
	if err != nil {
		return facts, fmt.Errorf("chronicle milestones: %w", err)
	}
	return facts, nil
}

// ChronicleEntry is one entry to store. Empty strings are stored as NULL for the player columns.
type ChronicleEntry struct {
	Key            string
	Kind           string
	At             time.Time
	PlayerUID      string
	OtherPlayerUID string
	GroupUID       *int
	Subject        string
	Detail         string
	Value          *float64
}

// AddChronicleEntries stores entries, ignoring any whose key is already stored. It returns the
// keys of those that were new.
func (s *Store) AddChronicleEntries(ctx context.Context, worldID string, entries []ChronicleEntry) ([]string, error) {
	var added []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		added, err = addChronicleEntries(ctx, tx, worldID, entries)
		return err
	})
	return added, err
}

func addChronicleEntries(ctx context.Context, tx pgx.Tx, worldID string, entries []ChronicleEntry) ([]string, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	b := &pgx.Batch{}
	for _, e := range entries {
		b.Queue(`
			INSERT INTO chronicle_entries
				(world_id, entry_key, kind, occurred_at, player_uid, other_player_uid, group_uid, subject, detail, value)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (world_id, entry_key) DO NOTHING
			RETURNING entry_key`,
			worldID, e.Key, e.Kind, e.At, nullIfEmpty(e.PlayerUID), nullIfEmpty(e.OtherPlayerUID), e.GroupUID, e.Subject, e.Detail, e.Value)
	}
	br := tx.SendBatch(ctx, b)
	var added []string
	for range entries {
		var key string
		err := br.QueryRow().Scan(&key)
		switch {
		case err == nil:
			added = append(added, key)
		case errors.Is(err, pgx.ErrNoRows): // already stored
		default:
			br.Close()
			return nil, fmt.Errorf("adding chronicle entry: %w", err)
		}
	}
	return added, br.Close()
}

// ChronicleProgress is how far a world's projection has got.
type ChronicleProgress struct {
	Version          int
	AccoladesThrough *time.Time // the last checkpoint whose standings were replayed
}

// GetChronicleProgress returns the world's progress; ok is false if it was never projected.
func (s *Store) GetChronicleProgress(ctx context.Context, worldID string) (p ChronicleProgress, ok bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT version, accolades_through FROM chronicle_progress WHERE world_id = $1`, worldID).
		Scan(&p.Version, &p.AccoladesThrough)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, false, nil
	}
	if err != nil {
		return p, false, fmt.Errorf("chronicle progress: %w", err)
	}
	return p, true, nil
}

// ResetChronicle deletes the world's entries and starts its projection over at version.
func (s *Store) ResetChronicle(ctx context.Context, worldID string, version int) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM chronicle_entries WHERE world_id = $1`, worldID); err != nil {
			return fmt.Errorf("clearing chronicle: %w", err)
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO chronicle_progress (world_id, version, accolades_through) VALUES ($1, $2, NULL)
			ON CONFLICT (world_id) DO UPDATE SET version = excluded.version, accolades_through = NULL`, worldID, version)
		if err != nil {
			return fmt.Errorf("resetting chronicle progress: %w", err)
		}
		return nil
	})
}

// ChronicleCheckpoints returns the checkpoints (multiples of every since the Unix epoch) after
// after and at or before until that end an interval with any activity. Snapshots arrive for
// every minute anyone is online, and nothing can change the standings while nobody is.
func (s *Store) ChronicleCheckpoints(ctx context.Context, worldID string, after *time.Time, until time.Time, every time.Duration) ([]time.Time, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT cp FROM (
			SELECT DISTINCT date_bin($4, bucket, 'epoch') + $4 AS cp FROM player_snapshots
			WHERE world_id = $1 AND ($2::timestamptz IS NULL OR bucket >= $2)
		) c WHERE cp <= $3 ORDER BY cp`, worldID, after, until, every)
	if err != nil {
		return nil, fmt.Errorf("chronicle checkpoints: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[time.Time])
}

// CommitAccoladeCheckpoint stores the entries from replaying one checkpoint and records it as
// done, together, so a crash can't replay a checkpoint twice or skip one. It returns the keys of the
// new entries, and does nothing if the projection was reset to another version meanwhile.
func (s *Store) CommitAccoladeCheckpoint(ctx context.Context, worldID string, version int, at time.Time, entries []ChronicleEntry) ([]string, error) {
	var added []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE chronicle_progress SET accolades_through = $3 WHERE world_id = $1 AND version = $2`,
			worldID, version, at)
		if err != nil {
			return fmt.Errorf("recording checkpoint: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		added, err = addChronicleEntries(ctx, tx, worldID, entries)
		return err
	})
	return added, err
}

// RivalryToldSince reports whether an entry of this kind and subject between these two players
// (in either direction) was stored at or after since.
func (s *Store) RivalryToldSince(ctx context.Context, worldID, kind, subject, a, b string, since time.Time) (bool, error) {
	var told bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM chronicle_entries
			WHERE world_id = $1 AND kind = $2 AND subject = $3 AND occurred_at >= $6
				AND ((player_uid = $4 AND other_player_uid = $5) OR (player_uid = $5 AND other_player_uid = $4))
		)`, worldID, kind, subject, a, b, since).Scan(&told)
	if err != nil {
		return false, fmt.Errorf("chronicle rivalry: %w", err)
	}
	return told, nil
}

// ChronicleRecord is a stored entry with the names it mentions, for display.
type ChronicleRecord struct {
	Key            string
	Kind           string
	At             time.Time
	PlayerUID      string
	PlayerName     string
	OtherPlayerUID string
	OtherName      string
	GroupUID       *int
	// The faction's current name and heraldry; empty when the entry has none.
	GroupName                                  string
	PrimaryColor, SecondaryColor, Crest, Motto string
	Subject                                    string
	Detail                                     string
	Value                                      *float64
}

// ChronicleCursor marks a place in the Chronicle, newest first: the entries after it are older.
type ChronicleCursor struct {
	At  time.Time
	Key string
}

// chronicleRecordQuery selects entries with the names they mention; callers add the WHERE.
const chronicleRecordQuery = `
	SELECT e.entry_key, e.kind, e.occurred_at,
		coalesce(e.player_uid, ''), coalesce(p.name, ''), coalesce(e.other_player_uid, ''), coalesce(o.name, ''),
		e.group_uid, coalesce(g.name, ''), coalesce(g.primary_color, ''), coalesce(g.secondary_color, ''),
		coalesce(g.crest, ''), coalesce(g.motto, ''),
		e.subject, e.detail, e.value
	FROM chronicle_entries e
	LEFT JOIN players p ON p.player_uid = e.player_uid
	LEFT JOIN players o ON o.player_uid = e.other_player_uid
	LEFT JOIN player_groups g ON g.world_id = e.world_id AND g.group_uid = e.group_uid
	WHERE e.world_id = $1 `

func scanChronicleRecords(rows pgx.Rows) ([]ChronicleRecord, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ChronicleRecord, error) {
		var c ChronicleRecord
		err := r.Scan(&c.Key, &c.Kind, &c.At, &c.PlayerUID, &c.PlayerName, &c.OtherPlayerUID, &c.OtherName,
			&c.GroupUID, &c.GroupName, &c.PrimaryColor, &c.SecondaryColor, &c.Crest, &c.Motto,
			&c.Subject, &c.Detail, &c.Value)
		return c, err
	})
}

// ListChronicle returns up to limit entries, newest first, older than before when it's set.
func (s *Store) ListChronicle(ctx context.Context, worldID string, before *ChronicleCursor, limit int) ([]ChronicleRecord, error) {
	var at *time.Time
	var key string
	if before != nil {
		at, key = &before.At, before.Key
	}
	rows, err := s.pool.Query(ctx, chronicleRecordQuery+`
		AND ($2::timestamptz IS NULL OR (e.occurred_at, e.entry_key) < ($2, $3))
		ORDER BY e.occurred_at DESC, e.entry_key DESC
		LIMIT $4`, worldID, at, key, limit)
	if err != nil {
		return nil, fmt.Errorf("listing chronicle: %w", err)
	}
	return scanChronicleRecords(rows)
}

// ChronicleRecordsByKey returns the entries with these keys, oldest first.
func (s *Store) ChronicleRecordsByKey(ctx context.Context, worldID string, keys []string) ([]ChronicleRecord, error) {
	rows, err := s.pool.Query(ctx, chronicleRecordQuery+`
		AND e.entry_key = ANY($2)
		ORDER BY e.occurred_at, e.entry_key`, worldID, keys)
	if err != nil {
		return nil, fmt.Errorf("chronicle records: %w", err)
	}
	return scanChronicleRecords(rows)
}
