# civsim mod

A server-only Vintage Story mod. It hooks into game events and POSTs them in batches to the
Civilization Simulator backend (`../web`). Clients don't need to install it.

## Building

Requires the .NET 10 SDK and a Vintage Story 1.22.7+ install (the mod compiles against
`VintagestoryAPI.dll`).

```sh
export VINTAGE_STORY=/path/to/vintagestory   # folder containing VintagestoryAPI.dll
cd mod
dotnet build -c Release                     # -> dist/civsim_0.1.0.zip
```

Copy the zip into the server's `Mods/` folder. The server must run Vintage Story 1.22.7 or newer: `modinfo.json` declares it as the minimum game version, so an older server reports the mod as needing a newer game instead of failing in some less obvious way.

## Configuration

On first start the mod writes `ModConfig/civsim.json` in the server's data folder:

| Key | Default | Meaning |
|---|---|---|
| `Endpoint` | `""` | URL to POST batches to. **Empty means dry-run**: batches are summarized in the server log and not sent. |
| `ApiKey` | `""` | Sent as `Authorization: Bearer <key>` |
| `ServerId` | `""` | Identifies this server in every batch. Falls back to the world's savegame id. |
| `FlushIntervalSeconds` | `5` | How often the queue is flushed |
| `MaxBatchSize` | `500` | Events per POST. A full batch flushes early. |
| `MaxQueueSize` | `50000` | In-memory buffer while the backend is unreachable. The oldest events are dropped past this. |
| `RequestTimeoutSeconds` | `10` | |
| `PlayerSnapshotIntervalSeconds` | `5` | Periodic `player_snapshot` per online player. `0` turns it off. Frequent enough for live views; the backend stores only the latest sample per player per minute. |
| `IncludeChatContent` | `false` | Include chat text in `chat_message` (otherwise only its length) |
| `LogPayloads` | `false` | Log full batch JSON (debugging) |
| `DisabledEvents` | `[]` | Event types to suppress, e.g. `["chat_message"]` |

Admin commands (need the `controlserver` privilege): `/civsim status` and `/civsim flush`.

### Faction heraldry: `/faction`

Vintage Story player groups are shown on the stats site as factions. A group's leader (its owner) can decorate it in game, without any web login, because the game server already knows who is speaking and who leads which group:

| Command | Who | Effect |
|---|---|---|
| `/faction` or `/faction show` | anyone | Show your factions' heraldry |
| `/faction palette` | anyone | List the colours, each drawn in its own colour |
| `/faction crests` | anyone | List the crests |
| `/faction colors <primary> <secondary>` | leader | Set the faction's colours (`/faction colors reset` clears them). Alias: `colours` |
| `/faction crest <name>` | leader | Set the crest (`/faction crest none` clears it) |
| `/faction motto <text>` | leader | Set a motto of up to 80 characters (`/faction motto` alone clears it) |
| `/faction choose <faction name>` | leader of several | Choose which faction the commands above change |

Colours and crests come from a fixed set in `web/internal/factions/heraldry.json`, which this mod embeds at build time; the site embeds the same file, so the names always agree. Choices are stored by name in the world save (key `civsim:factions`), so they belong to that world, and are sent with every snapshot. The site draws the crest in the secondary colour on a shield of the primary.

## Delivery

- Game event handlers only build a small object and enqueue it. A background task does all HTTP.
- Failed sends (network errors, 5xx, 408, 429) are retried with exponential backoff (up to 60s), and
  newer events stay queued behind them. Other 4xx responses drop the batch, since a retry would fail the same way.
- Delivery is at-least-once. **The backend should de-duplicate on `events[].id`.**
- On shutdown the mod makes one final flush attempt, capped at 5s.
- Any 2xx response counts as success.

## Wire format

`POST <Endpoint>` with `Content-Type: application/json`:

```json
{
  "schema_version": 1,
  "server_id": "my-server",
  "world_id": "3f1c…",
  "mod_version": "0.1.0",
  "sent_at": "2026-12-09T20:15:03.123Z",
  "events": [
    {
      "id": "9b2e5c0d4f6a4c1e8a7b3d2f1e0c9b8a",
      "type": "block_placed",
      "occurred_at": "2026-12-09T20:15:01.456Z",
      "game_time": { "total_days": 12.4375, "year": 0, "month": 5, "day_of_year": 132, "hour_of_day": 10.5 },
      "player": { "uid": "abc123…", "name": "Steve" },
      "position": { "x": 512010, "y": 112, "z": 511987, "dimension": 0 },
      "data": { "block_code": "game:cobblestone-granite", "replaced_block_code": null }
    }
  ]
}
```

Notes:
- `id` is unique per event. `occurred_at` is real UTC time and `game_time` is the in-game calendar.
- `position` uses absolute world coordinates. The in-game HUD shows coordinates relative to the map
  centre (`map_size / 2` from `server_start`). For player events it is the player's position, and for
  block or kill events it is where the block or victim was.
- Fields with null values may be left out. `world_id` changes when the world is reset, which
  makes it usable as a "season" key.

### Event types

| `type` | `player` | `data` fields |
|---|---|---|
| `server_start` | none | `game_version`, `world_name`, `seed`, `map_size` `[x,y,z]`, `default_spawn` |
| `server_stop` | none | none. A `player_leave` with reason `server_stop` is sent first for everyone online. |
| `player_first_join` | ✓ | none. Sent the first time a player ever joins this world. |
| `player_join` | ✓ | `role` |
| `player_leave` | ✓ | `reason` (`disconnect` or `server_stop`), `session_seconds` |
| `player_respawn` | ✓ | none |
| `player_death` | victim | `damage_source`, `damage_type`, `pvp` (bool), `killer_entity_code`?, `killer_player` `{uid,name}`?, `source_entity_code`? (a projectile etc.) |
| `creature_killed` | killer | `entity_code`, `entity_id`, `damage_source`, `damage_type`, `source_entity_code`? |
| `block_placed` | ✓ | `block_code`, `replaced_block_code` |
| `block_broken` | ✓ | `block_code`, `held_item_code` (whatever was in hand, not necessarily a tool) |
| `chat_message` | ✓ | `channel_id`, `length`, `message` (only with `IncludeChatContent`). Both are for the typed text only, without the game's `<strong>Name:</strong>` prefix. |
| `player_snapshot` | ✓ | `game_mode`, `health`, `max_health`, `saturation`, `groups` (sent periodically). `groups` is the player's current group memberships, `[{"uid": 3, "name": "The Iron Pact", "level": "owner", "primary_color": "gules", "secondary_color": "or", "crest": "swords", "motto": "Steel before silver"}]`, where `level` is `owner`, `op` or `member`, and the heraldry fields (set with `/faction`) are omitted when unset. It's an empty list when the player is in no group. |

`damage_source` and `damage_type` are the game's `EnumDamageSource` and `EnumDamageType` names
(`Player`, `Entity`, `Fall`, `Drown`, …; `BluntAttack`, `PiercingAttack`, `Fire`, …).
Block, item and entity codes are full asset codes such as `game:rock-granite` or `game:wolf-male`.
