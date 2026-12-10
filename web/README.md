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
| Adventurers in a world by faction, live: one box per faction (1 to 3 per row by width), leader first, then officers, then members, with players in no faction under Wanderers | `/worlds/:worldID/players` |
| One adventurer: stats, live vitals, vitals charts (1h/6h/24h), days-played heatmap, top blocks and creatures, deaths | `/worlds/:worldID/players/:username` |
| Accolades, live: each title's current champion and runner-up | `/worlds/:worldID/accolades` |
| Map, live: online overworld players as named dots in their faction's colour, on a view that fits them all at one scale (north up) and refits as they move | `/worlds/:worldID/map` |
| Chronicle, live: the realm's history, newest first, a day at a time (60 entries a page, with older pages behind it) | `/worlds/:worldID/chronicle` |

**Live updates.** Each page opens one stream (`/worlds/:worldID/live/players[/:username]`) with `data-init="@get(...)"`. When a batch is stored, the ingest handler tells an in-process hub (`internal/live`) which players changed. Each open stream then re-renders its live fragment from Postgres, and Datastar morphs it in by element id. A stream renders at most once a second, plus every 10s regardless, so a player who stops sending snapshots drops offline without any other activity.

**Online status and time played come from snapshots,** not join/leave events, which can be missed. A player is online if they sent a snapshot (or joined) in the last 30s with no leave after it. Time played is the number of stored snapshot minutes.

**Accolades** are titles held by the world's best at something, defined in `internal/accolades` and computed only from stats already collected (no extra game events). They are Wayfarer (farthest travelled), Builder (blocks placed and broken), Ruthless (adventurers slain), Hunter (animals slain), Paladin (drifters and other monsters slain), Farmer (crops harvested), Miner (ore mined), Delver (deepest Y reached), Mountaineer (highest Y reached), Northerner and Southerner (farthest north and south reached in the overworld; north is -Z, shown as blocks north or south of the world's spawn once a `server_start` has supplied it), Devoted (time played), Herald (messages sent), and two gently mocking ones listed last so they never displace a better title beside a name: Ill-Fated (most deaths) and Fickle (most distinct factions joined, counted from `player_group_history`; it takes at least two to qualify).

- **Order matters.** The order of `accolades.Definitions` decides which title appears beside a player's name in lists when they hold several. Their own page and the Accolades page show all of them.
- **Ties** go to whoever arrived in the world first, so a newcomer has to beat a record, not just match it.
- **Travel** is the horizontal distance between consecutive stored minutes. Steps across an offline gap, into another dimension, or longer than 1,500 blocks (a teleport or respawn) are dropped.
- **Monsters and animals** are told apart by creature code (see `accolades.Query`); straw dummies, armour stands and boats count as neither.
- **Standings are cached for 5 seconds per world,** so every list and stream shares one set of aggregate queries rather than running them on each render.

**The Chronicle** tells a world's history: its founding, arrivals, deaths (by creature, fall, drowning, fire, hunger, poison, or another player's hand), factions founded and joined, titles changing hands, and milestones (10, 25, 50, 100… hours played; 1,000, 10,000… blocks placed). Each entry gets a game-icons.net icon and a sentence picked from a few phrasings (by a hash of the entry, so it always reads the same).

- **It is a projection.** `internal/chronicle` derives every entry from the stats already stored, under a deterministic key (`death:<event_id>`, `founded:<group_uid>`, `hours:<player_uid>:100`…), into `chronicle_entries`. Nothing is recorded only there: delete the table's rows and it rebuilds the same Chronicle from history. Changing how entries are derived only needs `chronicle.Version` bumped; on startup, every world whose Chronicle was built by another version is rebuilt.
- **Titles are replayed.** Who held each accolade is decided by recomputing the standings as they were at fixed checkpoints (every 10 minutes on the clock, for intervals in which anyone was online), each replayed 2 minutes after it passes so late-arriving batches are counted. A title changing hands between checkpoints is chronicled at the checkpoint. Replaying a few weeks of history takes well under a minute. Two players trading a title back and forth are told once: after one takes it from the other, their further exchanges of it go unchronicled for 6 hours.
- **It runs on its own goroutine,** prompted by ingest: new deaths, arrivals and memberships appear within a few seconds; titles within about 12 minutes. Open Chronicle pages update live.
- **Not chronicled (yet):** leaving a faction, renaming one, and anything else the stats don't record over time.

Times display in the server's local timezone; set `TZ` (e.g. `TZ=America/Chicago`) to override.

## Testing

```sh
CGO_ENABLED=0 go test ./...                                   # unit tests only
CIVSIM_TEST_DATABASE_URL="$DATABASE_URL" CGO_ENABLED=0 go test ./...   # plus Postgres integration tests
```

Each integration test creates its own `civsim_test_*` schema and drops it afterwards, so it's safe to point at the dev database.

### Fake data for local development

`cmd/devseed` posts fake players to a running backend through the real ingest endpoint: 17 adventurers in four factions (with leaders, officers, one player in two factions, and a few wanderers), about three weeks of play history, and optionally players who stay online.

```sh
go run ./cmd/devseed -world <world_id> -server <server_id>              # history only
go run ./cmd/devseed -world <world_id> -server <server_id> -live -days 0  # keep 6 players online; ctrl-c to log them off
```

Pass the world's real `server_id`, because every batch updates `worlds.server_id`. Re-running on the same day is a no-op, because history event ids come from the seed and the date. Fake players' uids start with `devseed-`; to remove them:

```sql
BEGIN;
-- The Chronicle mentions fake players too; it rebuilds itself from what's left on the next start.
DELETE FROM chronicle_entries;
DELETE FROM chronicle_progress;
DELETE FROM player_group_members WHERE player_uid LIKE 'devseed-%';
DELETE FROM player_group_history WHERE player_uid LIKE 'devseed-%';
DELETE FROM player_groups g WHERE NOT EXISTS (SELECT 1 FROM player_group_members m WHERE m.world_id = g.world_id AND m.group_uid = g.group_uid);
DELETE FROM player_deaths WHERE player_uid LIKE 'devseed-%' OR killer_player_uid LIKE 'devseed-%';
DELETE FROM player_action_counts WHERE player_uid LIKE 'devseed-%';
DELETE FROM player_snapshots WHERE player_uid LIKE 'devseed-%';
DELETE FROM player_joins WHERE player_uid LIKE 'devseed-%';
DELETE FROM player_leaves WHERE player_uid LIKE 'devseed-%';
DELETE FROM player_respawns WHERE player_uid LIKE 'devseed-%';
DELETE FROM world_players WHERE player_uid LIKE 'devseed-%';
DELETE FROM players WHERE player_uid LIKE 'devseed-%';
DELETE FROM ingested_events WHERE event_id LIKE 'devseed-%';
COMMIT;
```

## Data model

Every stat is namespaced by **world**: one playthrough, i.e. one fresh save. `world_id` is the savegame's own UUID, sent by the mod, so resetting a server starts a new world automatically and the old world's stats stay as they were. `server_id` (the mod's `ServerId` setting) groups the worlds one server has run over time. One instance of this service can take events from any number of servers at once.

| Table | Shape | Contents |
|---|---|---|
| `worlds` | namespace | One row per world. `label` is a free-form name for the playthrough ("December 2026"); nothing sets it yet, so update it by hand. `spawn_x`/`spawn_z` come from `server_start` and are what the in-game HUD measures coordinates from. |
| `players`, `world_players` | dimensions | Players are global (latest name wins); `world_players` records who played in which world. |
| `player_action_counts` | **counters** | Per-minute buckets (matching `player_snapshots`; use `date_trunc` for coarser views) of `block_broken`, `block_placed`, `creature_killed` and `chat_message`, per player, per `subject` (block or creature code; `''` for chat). |
| `player_joins`, `player_leaves`, `player_deaths`, `player_respawns`, `server_lifecycle_events` | **discrete events** | Every occurrence, full fidelity. PvP kills are the `player_deaths` rows with `killer_player_uid` set. |
| `player_snapshots` | **gauges** | Timeseries of sampled player state (position, health, saturation and game mode) at one row per player per minute. The mod samples every 5s, and only the latest sample in each minute is kept. `bucket` is the minute and `captured_at` is the real time of the kept sample. |
| `player_groups`, `player_group_members` | **current state** | Vintage Story player groups, shown as factions, and who is in them with their level (`owner` is the leader, `op` an officer, or `member`). Mirrored from the `groups` list in each player's latest snapshot: a newer snapshot replaces the player's memberships, an older one arriving late is ignored (`world_players.groups_observed_at`), and a snapshot without the field leaves them alone. Offline players keep their last known memberships. `player_groups` also holds each faction's heraldry (`primary_color`, `secondary_color`, `crest`, `motto`), set in game with `/faction` and mirrored the same way: the newest snapshot wins, and NULL means unset. Colours and crests are stored as names from `internal/factions/heraldry.json`, which the mod embeds too; the site resolves them and ignores unknown names, so a colour can be retuned there without touching any save. |
| `player_group_history` | **history** | Every faction each player has ever been seen in (rows are only added), since `player_group_members` only holds current membership. Feeds the Fickle accolade. |
| `chronicle_entries`, `chronicle_progress` | **projection** | The Chronicle (see above), derived entirely from the tables above and safe to delete: `chronicle_progress` records how far each world's projection has got and with which version of its logic. |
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

## Credits

- **Icons** by [Lorc](https://lorcblog.blogspot.com) and [Delapouite](https://delapouite.com) from [game-icons.net](https://game-icons.net), licensed under [CC BY 3.0](https://creativecommons.org/licenses/by/3.0/). The site footer credits them on every page, deriving the artist names from the icons in use. Only each icon's path data is kept, in `internal/site/icons_gen.go`; regenerate it or add icons with `tools/genicons` (instructions at the top of that file), and credit any new artist here.
- **[Datastar](https://data-star.dev)** v1.0.5 (MIT), vendored in `internal/site/static/datastar.js`.
