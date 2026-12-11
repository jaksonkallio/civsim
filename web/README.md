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
| `CIVSIM_PUBLIC_URL` | unset | Where the site is reachable, e.g. `https://civsim.example.com`. Webhook messages link to it; unset, they carry no links. |
| `CIVSIM_WEBHOOKS_FILE` | unset | A JSON file of webhooks to mirror new Chronicle entries to (see [Chronicle webhooks](#chronicle-webhooks)). |

Point the mod at it by setting `"Endpoint": "http://<host>:8080/api/v1/events"` in the server's `ModConfig/civsim.json`.

### Endpoints

- `POST /api/v1/events` takes a mod batch (format in `mod/README.md`) and returns `{"received", "stored", "duplicates", "skipped"}`.
  - **400:** a bad envelope (invalid JSON, unknown `schema_version`, missing `server_id`/`world_id`). The mod drops the batch, since resending won't help.
  - **500:** a database failure. The mod retries the batch later.
  - Unknown event types or malformed events inside an otherwise good batch are skipped and reported in `skipped`; they don't fail the batch.
- `GET /healthz` returns 200 when the database is reachable.

### Nix

The repo is a flake (`flake.nix` at its root, the rest in `nix/`):

```sh
nix build                       # ./result/bin/civsim-web, after running the unit tests
nix develop                     # Go, gopls and Postgres
nix build .#checks.x86_64-linux.nixos -L   # boots a VM with the NixOS module and a real Postgres
```

On NixOS, add the flake as an input and import its module:

```nix
# inputs.civsim.url = "github:jaksonkallio/civsim";
{
  imports = [ inputs.civsim.nixosModules.default ];
  services.civsim-web = {
    enable = true;
    publicUrl = "https://civsim.example.com";
    environmentFile = "/run/secrets/civsim.env";            # CIVSIM_API_KEY=...
    webhooksFile = "/run/secrets/civsim-webhooks.json";     # optional
  };
}
```

By default the module also runs Postgres on the host, with a `civsim` database and role that the service reaches over the Unix socket with peer authentication, so there is no database password to manage. For a database elsewhere, set `database.createLocally = false` and put `DATABASE_URL` in `environmentFile`. The service listens on `127.0.0.1:8080` for a reverse proxy in front of it; set `address = "0.0.0.0"` and `openFirewall = true` to expose it directly. Give secret files as path strings, not Nix paths, which would be copied into the world-readable store; both are read by systemd (the webhooks file as a credential), so they can stay readable by root alone. The service runs as its own `civsim` user, sandboxed by systemd.

When `go.mod` or `go.sum` changes, `vendorHash` in `nix/package.nix` must be updated: set it to `lib.fakeHash`, run `nix build`, and copy in the hash it reports.

## Stats site

Server-rendered HTML kept live by [Datastar](https://data-star.dev) over SSE. There is no JavaScript of our own: the only script is the Datastar bundle (v1.0.5, vendored in `internal/site/static/` and served with a content-hashed URL). The charts and heatmap are SVG drawn in Go.

| Page | Path |
|---|---|
| Realm selector (newest world first) | `/` |
| Adventurers in a world by faction, live: one box per faction (1 to 3 per row by width), leader first, then officers, then members, with players in no faction under Wanderers. The tab counts the adventurers online ("Adventurers 3"); every page's live stream keeps the tabs current. While the realm is closed, a banner at the top says when it next opens. | `/worlds/:worldID/players` |
| One adventurer: stats, live vitals, vitals charts (1h/6h/24h), days-played heatmap, top blocks and creatures, deaths | `/worlds/:worldID/players/:username` |
| Accolades, live: each title's current champion and runner-up | `/worlds/:worldID/accolades` |
| Map, live: online overworld players as named dots in their faction's colour, on a view that fits them all at one scale (north up) and refits as they move | `/worlds/:worldID/map` |
| Chronicle, live: the realm's history, newest first, a day at a time (60 entries a page, with older pages behind it) | `/worlds/:worldID/chronicle` |
| Sessions: whether the realm is open now, and its coming and past sessions, as the mod's `Realm` config schedules them. The tab appears on every page of a realm that keeps a schedule, with how long the running session has left ("Sessions 2h"). Times are in the realm's own time zone. | `/worlds/:worldID/sessions` |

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

### Chronicle webhooks

New Chronicle entries can be mirrored to webhooks: a Discord channel, or any endpoint that takes JSON. List them in the file named by `CIVSIM_WEBHOOKS_FILE` (it holds the webhook URLs, which are secrets, so keep it out of the repo):

```json
{"webhooks": [
  {"name": "discord", "format": "discord", "url": "https://discord.com/api/webhooks/<id>/<token>",
   "servers": ["main"], "kinds": ["slain", "accolade_claimed", "faction_founded"]},
  {"name": "bot", "format": "json", "url": "https://example.com/civsim", "secret": "<random string>"}
]}
```

| Field | Meaning |
|---|---|
| `name` | Identifies the webhook in logs (its URL never is). Default `webhook N`. |
| `url` | Where to POST. For Discord, the channel's webhook URL (channel settings → Integrations → Webhooks). |
| `format` | `discord` (embeds, in Discord's format) or `json` (below). |
| `servers` | Only entries from these servers (the mod's `ServerId`, so a webhook follows a server across world resets). Empty: all. |
| `kinds` | Only these entry kinds: `world_begun`, `arrived`, `died`, `slain`, `faction_founded`, `faction_joined`, `accolade_claimed`, `milestone`. Empty: all. |
| `username` | Discord only: who the messages appear from. Default `The Chronicle`. |
| `secret` | JSON only: signs each payload (below). |

**A mirror, not a record.** The Chronicle on the site is the record. Delivery is best-effort and nothing about it is stored:

- Only entries the projector has **just written** are sent, never the Chronicle's history. A world's first projection and a rebuild after a version bump send nothing.
- Only entries from the **last 5 minutes** are sent, so stats arriving late (e.g. buffered by the mod while this service was down) don't flood a channel when they land. This is judged against the entry's own time, which for deaths and arrivals comes from the game server's clock, so keep that clock in sync.
- Each message is tried up to **5 times**, with exponential backoff (2s, 4s, 8s…). A rate limit waits as long as the server asks (Discord's `retry_after`). Any other 4xx (a deleted webhook) gives up at once. Retries live in memory, and each webhook's queue holds 100 messages, dropping the oldest when full.
- Entries are batched up to 10 per message (Discord's embed limit). Discord messages set `allowed_mentions` so a player named `@everyone` can't ping the channel, and escape Markdown in names, except inside link labels, where Discord shows escapes literally: there only square brackets are replaced, so a name can't break or add a link.

**JSON format.** Each POST is one batch:

```json
{"world": {"id": "<world uuid>", "server_id": "main", "name": "A new world", "url": "https://…/worlds/…/chronicle"},
 "entries": [{"key": "death:<event id>", "kind": "slain", "occurred_at": "2026-12-10T17:06:13Z",
              "text": "Aldric_Stone struck down Nyx_Thorn.", "icon": "bloody-sword", "emoji": "⚔️",
              "player": {"uid": "…", "name": "Nyx_Thorn", "url": "https://…"},
              "other_player": {"uid": "…", "name": "Aldric_Stone", "url": "https://…"}}]}
```

`key` is unique within the world and stable, so a receiver can use it to drop duplicates. Empty fields are left out: `note` (e.g. the value a title was won with), `faction` (`{"uid", "name", "url"}`, on faction entries), `subject`, `detail` and `value`. `player` is who the entry is about; `other_player` is a killer or a title's previous holder; `subject`, `detail` and `value` are as in `chronicle_entries`. With a `secret`, requests carry `X-Civsim-Timestamp` (Unix seconds) and `X-Civsim-Signature: sha256=<hex>`: the HMAC-SHA256, keyed by the secret, of the timestamp, a `.`, and the raw body. Check it with a constant-time comparison, and reject old timestamps to stop replays.

Times display in the server's local timezone; set `TZ` (e.g. `TZ=America/Chicago`) to override.

## Testing

```sh
CGO_ENABLED=0 go test ./...                                   # unit tests only
CIVSIM_TEST_DATABASE_URL="$DATABASE_URL" CGO_ENABLED=0 go test ./...   # plus Postgres integration tests
```

Each integration test creates its own `civsim_test_*` schema and drops it afterwards, so it's safe to point at the dev database.

**CI** (`.github/workflows/ci.yml`) runs on every pull request and push to `main`. It checks `gofmt`, runs `go vet`, builds, and runs all the tests with the race detector against a Postgres 17 service. Without `CIVSIM_TEST_DATABASE_URL` the integration tests skip themselves, except under CI (where `CI` is set), where they fail instead, so a broken database setup can't pass unnoticed. The same workflow builds and tests the mod, keeps each build's zip as a downloadable artifact for 14 days, and releases each new mod version on `main` as a GitHub release (see the mod README's "Versions and releases"). A third job runs `nix flake check`, building the package and running the NixOS VM test with KVM. Go's module and build caches are cached on `go.sum`, and the mod's one game file, `VintagestoryAPI.dll`, is cached per game version. The Nix job caches only what the flake builds itself (the check results and the vendored Go modules), not the toolchains `cache.nixos.org` already serves, so a change outside the flake's inputs passes it in seconds.

### Fake data for local development

`cmd/devseed` posts fake players to a running backend through the real ingest endpoint: 17 adventurers in four factions (with leaders, officers, one player in two factions, and a few wanderers), about three weeks of play history, and optionally players who stay online.

```sh
go run ./cmd/devseed -world <world_id> -server <server_id>              # history only
go run ./cmd/devseed -world <world_id> -server <server_id> -live -days 0  # keep 6 players online; ctrl-c to log them off
```

Each fake player has a knack (building, mining, hunting, travelling, fighting...), so titles spread across the realm as they would on a real server, and each faction has a home region, so the live map shows territories. More options:

- `-world-name <name>` sends a `server_start` naming the world, with its spawn, so the Chronicle opens with "Here begins..." and every player's arrival.
- `-realm <name> -tz <zone>` reports a session schedule (weekday evenings, and all day on Fridays and Saturdays) and keeps history to those sessions, for the Sessions tab.
- `-players A,B,C` keeps exactly those players online in `-live` mode, rather than a changing few.
- `-ago <days>` ends the history that many days ago, for a past realm.

The screenshots in the root README come from two realms seeded into their own schema (`search_path=showcase` on `DATABASE_URL`), with a session open and nine players online. The whole procedure, capture included, is the `screenshots` skill in `.claude/skills/screenshots/`:

```sh
go run ./cmd/devseed -world <old world> -server <id> -world-name Kivenranta -days 21 -ago 30 -seed 7
go run ./cmd/devseed -world <world> -server <id> -world-name Lumivaara -realm "The Long Winter" -tz America/Chicago -days 21 -seed 3 \
  -live -players Aldric_Stone,Brynja,Gwendolyn,Rowena,Maelis,Perrin_Wade,Isolde_Ash,Kestrel,Nyx_Thorn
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
- **[Datastar](https://data-star.dev)** v1.0.5 (MIT), vendored in `internal/site/static/datastar.js`, with its license notice beside it in `datastar.LICENSE.txt` (a `.txt` rather than `.md` so the Nix package, which leaves out Markdown, still embeds it with the script).
