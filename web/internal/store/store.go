// Package store persists ingested stats in Postgres.
package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jaksonkallio/civilization-simulator/web/internal/ingest"
	"github.com/jaksonkallio/civilization-simulator/web/internal/wire"
)

type Store struct {
	pool *pgxpool.Pool
}

// Open connects to Postgres. databaseURL is a libpq-style URL or DSN; any extra parameter such
// as search_path is passed through as a session setting.
func Open(ctx context.Context, databaseURL string) (*Store, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connecting to postgres: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Ingest writes one batch atomically. Events whose id was already ingested are ignored, which
// makes a retried batch (the mod delivers at least once) a no-op instead of a double count.
func (s *Store) Ingest(ctx context.Context, b *wire.Batch) (ingest.Result, error) {
	res := ingest.Result{Received: len(b.Events)}

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO worlds (world_id, server_id, mod_version) VALUES ($1, $2, $3)
			ON CONFLICT (world_id) DO UPDATE
			SET server_id = excluded.server_id, mod_version = excluded.mod_version, last_seen_at = now()`,
			b.WorldID, b.ServerID, nullIfEmpty(b.ModVersion)); err != nil {
			return fmt.Errorf("upserting world: %w", err)
		}

		fresh, dupes, err := claimEvents(ctx, tx, b)
		if err != nil {
			return err
		}
		res.Duplicates = dupes
		if len(fresh) == 0 {
			return nil
		}

		plan := ingest.Build(fresh)
		res.Stored = plan.Stored(len(fresh))
		res.Skipped = plan.Skipped

		if err := writePlan(ctx, tx, b.WorldID, plan); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return ingest.Result{}, err
	}
	return res, nil
}

// claimEvents records the batch's event ids and returns only the events not seen before, in
// their original order. Events without an id can't be de-duplicated and are dropped.
func claimEvents(ctx context.Context, tx pgx.Tx, b *wire.Batch) ([]wire.Event, int, error) {
	ids := make([]string, 0, len(b.Events))
	for _, e := range b.Events {
		if e.ID != "" {
			ids = append(ids, e.ID)
		}
	}
	rows, err := tx.Query(ctx, `
		INSERT INTO ingested_events (event_id, world_id)
		SELECT unnest($1::text[]), $2
		ON CONFLICT (event_id) DO NOTHING
		RETURNING event_id`, ids, b.WorldID)
	if err != nil {
		return nil, 0, fmt.Errorf("claiming event ids: %w", err)
	}
	claimed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, 0, fmt.Errorf("claiming event ids: %w", err)
	}

	isNew := make(map[string]bool, len(claimed))
	for _, id := range claimed {
		isNew[id] = true
	}
	fresh := make([]wire.Event, 0, len(claimed))
	for _, e := range b.Events {
		if isNew[e.ID] {
			fresh = append(fresh, e)
			delete(isNew, e.ID) // a repeat of the same id within this batch is a duplicate too
		}
	}
	return fresh, len(b.Events) - len(fresh), nil
}

// writePlan queues every write into one pgx batch: a single round trip, executed in order, so
// players exist before the rows that reference them.
func writePlan(ctx context.Context, tx pgx.Tx, worldID string, p *ingest.Plan) error {
	batch := &pgx.Batch{}

	if p.World != nil {
		batch.Queue(`UPDATE worlds SET world_name = $2, seed = $3, game_version = $4 WHERE world_id = $1`,
			worldID, nullIfEmpty(p.World.WorldName), p.World.Seed, nullIfEmpty(p.World.GameVersion))
	}

	for _, uid := range p.SortedPlayerUIDs() {
		pl := p.Players[uid]
		batch.Queue(`
			INSERT INTO players (player_uid, name, first_seen_at, last_seen_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT (player_uid) DO UPDATE SET
				name          = CASE WHEN excluded.last_seen_at >= players.last_seen_at THEN excluded.name ELSE players.name END,
				first_seen_at = LEAST(players.first_seen_at, excluded.first_seen_at),
				last_seen_at  = GREATEST(players.last_seen_at, excluded.last_seen_at)`,
			uid, pl.Name, pl.FirstSeen, pl.LastSeen)
		batch.Queue(`
			INSERT INTO world_players (world_id, player_uid, first_joined_at, first_seen_at, last_seen_at) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (world_id, player_uid) DO UPDATE SET
				first_joined_at = COALESCE(world_players.first_joined_at, excluded.first_joined_at),
				first_seen_at   = LEAST(world_players.first_seen_at, excluded.first_seen_at),
				last_seen_at    = GREATEST(world_players.last_seen_at, excluded.last_seen_at)`,
			worldID, uid, pl.FirstJoinedAt, pl.FirstSeen, pl.LastSeen)
	}

	for _, k := range p.SortedCounterKeys() {
		batch.Queue(`
			INSERT INTO player_action_counts (world_id, player_uid, action, subject, bucket, count) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (world_id, player_uid, action, subject, bucket) DO UPDATE
			SET count = player_action_counts.count + excluded.count`,
			worldID, k.PlayerUID, k.Action, k.Subject, k.Bucket, p.Counters[k])
	}

	for _, j := range p.Joins {
		batch.Queue(`
			INSERT INTO player_joins (event_id, world_id, player_uid, occurred_at, game_total_days, x, y, z, dimension, role)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT DO NOTHING`,
			baseArgs(j.Base, worldID, j.PlayerUID, nullIfEmpty(j.Role))...)
	}
	for _, l := range p.Leaves {
		batch.Queue(`
			INSERT INTO player_leaves (event_id, world_id, player_uid, occurred_at, game_total_days, x, y, z, dimension, reason, session_seconds)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) ON CONFLICT DO NOTHING`,
			baseArgs(l.Base, worldID, l.PlayerUID, nullIfEmpty(l.Reason), l.SessionSeconds)...)
	}
	for _, d := range p.Deaths {
		batch.Queue(`
			INSERT INTO player_deaths (event_id, world_id, player_uid, occurred_at, game_total_days, x, y, z, dimension,
				damage_source, damage_type, pvp, killer_player_uid, killer_entity_code, source_entity_code)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15) ON CONFLICT DO NOTHING`,
			baseArgs(d.Base, worldID, d.PlayerUID,
				nullIfEmpty(d.DamageSource), nullIfEmpty(d.DamageType), d.PvP,
				nullIfEmpty(d.KillerPlayerUID), nullIfEmpty(d.KillerEntityCode), nullIfEmpty(d.SourceEntityCode))...)
	}
	for _, r := range p.Respawns {
		batch.Queue(`
			INSERT INTO player_respawns (event_id, world_id, player_uid, occurred_at, game_total_days, x, y, z, dimension)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT DO NOTHING`,
			baseArgs(r.Base, worldID, r.PlayerUID)...)
	}
	for _, l := range p.Lifecycle {
		batch.Queue(`
			INSERT INTO server_lifecycle_events (event_id, world_id, occurred_at, game_total_days, kind, game_version)
			VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`,
			l.EventID, worldID, l.OccurredAt, l.GameTotalDays, l.Kind, nullIfEmpty(l.GameVersion))
	}
	for _, s := range p.Snapshots {
		x, y, z, dim := posArgs(s.Position)
		// One row per player per minute, holding the latest sample. The WHERE keeps a sample that
		// arrives late (an older one in a retried batch) from overwriting a newer one.
		batch.Queue(`
			INSERT INTO player_snapshots (world_id, player_uid, bucket, captured_at, event_id, game_total_days, x, y, z, dimension,
				game_mode, health, max_health, saturation)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
			ON CONFLICT (world_id, player_uid, bucket) DO UPDATE SET
				captured_at = excluded.captured_at, event_id = excluded.event_id, game_total_days = excluded.game_total_days,
				x = excluded.x, y = excluded.y, z = excluded.z, dimension = excluded.dimension,
				game_mode = excluded.game_mode, health = excluded.health, max_health = excluded.max_health,
				saturation = excluded.saturation
			WHERE excluded.captured_at > player_snapshots.captured_at`,
			worldID, s.PlayerUID, s.Bucket, s.OccurredAt, s.EventID, s.GameTotalDays, x, y, z, dim,
			nullIfEmpty(s.GameMode), s.Health, s.MaxHealth, s.Saturation)
	}

	if batch.Len() == 0 {
		return nil
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("writing stats: %w", err)
	}
	return nil
}

// baseArgs builds the argument list shared by player discrete tables:
// event_id, world_id, player_uid, occurred_at, game_total_days, x, y, z, dimension, then extra.
func baseArgs(b ingest.Base, worldID, playerUID string, extra ...any) []any {
	x, y, z, dim := posArgs(b.Position)
	args := []any{b.EventID, worldID, playerUID, b.OccurredAt, b.GameTotalDays, x, y, z, dim}
	return append(args, extra...)
}

func posArgs(p *wire.Position) (x, y, z, dim any) {
	if p == nil {
		return nil, nil, nil, nil
	}
	return p.X, p.Y, p.Z, p.Dimension
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
