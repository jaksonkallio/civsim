# civsim web

The Civilization Simulator backend: one Go service that ingests the event batches POSTed by the Vintage Story mod (`../mod`), stores them as stats in Postgres, and serves a live stats site.

## Running

```sh
cd web
export DATABASE_URL='postgres:///localdev?host=/run/postgresql&user=localdev'   # the desktop's local dev database
CGO_ENABLED=0 go run .
```

Migrations run automatically at startup ([golang-migrate](https://github.com/golang-migrate/migrate); files in `internal/store/migrations/`).

Nothing here needs cgo. `CGO_ENABLED=0` is only needed because this shell exports `CGO_ENABLED=1` without a C compiler on the PATH.

| Env var | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | required | Postgres URL or DSN. Extra parameters (e.g. `search_path=...`) become session settings. |
| `LISTEN_ADDR` | `:8080` | |
| `CIVSIM_API_KEY` | unset | When set, requests must send `Authorization: Bearer <key>`, which is the mod's `ApiKey` setting. Unset means no auth (a warning is logged). |
| `DEBUG` | unset | Any value turns on debug logging (one line per batch). |

Point the mod at it by setting `"Endpoint": "http://<host>:8080/api/v1/events"` in the server's `ModConfig/civsim.json`.

### Endpoints

- `POST /api/v1/events` takes a mod batch (format in `mod/README.md`) and returns `{"received", "stored", "duplicates", "skipped"}`.
  - **400:** a bad envelope (invalid JSON, unknown `schema_version`, missing `server_id`/`world_id`). The mod drops the batch, since resending won't help.
  - **500:** a database failure. The mod retries the batch later.
  - Unknown event types or malformed events inside an otherwise good batch are skipped and reported in `skipped`; they don't fail the batch.
- `GET /healthz` returns 200 when the database is reachable.

## Stats site

Server-rendered HTML kept live by [Datastar](https://data-star.dev) over SSE. There is no JavaScript of our own: the only script is the Datastar bundle (v1.0.5, vendored in `internal/site/static/` and served with a content-hashed URL). The charts and heatmap are SVG drawn in Go.

| Page | Path |
|---|---|
| Realm selector (newest world first) | `/` |
| Adventurers in a world, live | `/worlds/:worldID/players` |
| One adventurer: stats, live vitals, vitals charts (1h/6h/24h), days-played heatmap, top blocks and creatures, deaths | `/worlds/:worldID/players/:username` |

**Live updates.** Each page opens one stream (`/worlds/:worldID/live/players[/:username]`) with `data-init="@get(...)"`. When a batch is stored, the ingest handler tells an in-process hub (`internal/live`) which players changed. Each open stream then re-renders its live fragment from Postgres, and Datastar morphs it in by element id. A stream renders at most once a second, plus every 10s regardless, so a player who stops sending snapshots drops offline without any other activity.

**Online status and time played come from snapshots,** not join/leave events, which can be missed. A player is online if they sent a snapshot (or joined) in the last 30s with no leave after it. Time played is the number of stored snapshot minutes.

Times display in the server's local timezone; set `TZ` (e.g. `TZ=America/Chicago`) to override.

## Testing

```sh
CGO_ENABLED=0 go test ./...                                   # unit tests only
CIVSIM_TEST_DATABASE_URL="$DATABASE_URL" CGO_ENABLED=0 go test ./...   # plus Postgres integration tests
```

Each integration test creates its own `civsim_test_*` schema and drops it afterwards, so it's safe to point at the dev database.

## Data model

Every stat is namespaced by **world**: one playthrough, i.e. one fresh save. `world_id` is the savegame's own UUID, sent by the mod, so resetting a server starts a new world automatically and the old world's stats stay as they were. `server_id` (the mod's `ServerId` setting) groups the worlds one server has run over time. One instance of this service can take events from any number of servers at once.

| Table | Shape | Contents |
|---|---|---|
| `worlds` | namespace | One row per world. `label` is a free-form name for the playthrough ("December 2026"); nothing sets it yet, so update it by hand. |
| `players`, `world_players` | dimensions | Players are global (latest name wins); `world_players` records who played in which world. |
| `player_action_counts` | **counters** | Per-minute buckets (matching `player_snapshots`; use `date_trunc` for coarser views) of `block_broken`, `block_placed`, `creature_killed` and `chat_message`, per player, per `subject` (block or creature code; `''` for chat). |
| `player_joins`, `player_leaves`, `player_deaths`, `player_respawns`, `server_lifecycle_events` | **discrete events** | Every occurrence, full fidelity. PvP kills are the `player_deaths` rows with `killer_player_uid` set. |
| `player_snapshots` | **gauges** | Timeseries of sampled player state (position, health, saturation and game mode) at one row per player per minute. The mod samples every 5s, and only the latest sample in each minute is kept. `bucket` is the minute and `captured_at` is the real time of the kept sample. |
| `ingested_events` | bookkeeping | Every accepted event id (see below). |

**Idempotency.** The mod delivers at least once, because it resends a batch whose response it didn't get. Counters are increments, so a replay would double-count. Each batch therefore claims its event ids in `ingested_events` first and writes only the events that weren't already there, all in one transaction. `ingested_events` can be pruned after a few days if it grows large, since the mod never retries for that long.

### Example queries

```sql
-- Blocks broken per player in a world
SELECT p.name, sum(c.count) AS blocks
FROM player_action_counts c JOIN players p USING (player_uid)
WHERE c.world_id = $1 AND c.action = 'block_broken'
GROUP BY p.name ORDER BY blocks DESC;

-- PvP kill leaderboard
SELECT k.name AS killer, count(*) AS kills
FROM player_deaths d JOIN players k ON k.player_uid = d.killer_player_uid
WHERE d.world_id = $1
GROUP BY k.name ORDER BY kills DESC;

-- Total playtime per player
SELECT p.name, round((sum(l.session_seconds) / 3600)::numeric, 1) AS hours
FROM player_leaves l JOIN players p USING (player_uid)
WHERE l.world_id = $1
GROUP BY p.name ORDER BY hours DESC;
```
