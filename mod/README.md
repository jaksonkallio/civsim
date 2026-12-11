| `Schedules` | `[]` | Recurring sessions. Each runs on `DaysOfWeek` (`"MON"` or `"Monday"`) and/or `DaysOfMonth` (1 to 31): a day in either list counts, and with neither, every day does. `At` is when it starts, as a 24-hour time (`"19:00"`), and `Duration` is how long it lasts (`4h`, `90m`, `1h30m`). For several start times a day, add a schedule for each. Overlapping sessions merge into one. |# civsim mod

A server-only Vintage Story mod. It hooks into game events and POSTs them in batches to the
Civilization Simulator backend (`../web`). Clients don't need to install it.

## Building

Requires the .NET 10 SDK and a Vintage Story 1.22.7+ install (the mod compiles against
`VintagestoryAPI.dll` and `VintagestoryLib.dll`).

```sh
export VINTAGE_STORY=/path/to/vintagestory   # folder containing VintagestoryAPI.dll and VintagestoryLib.dll
cd mod
dotnet build -c Release                     # -> dist/civsim_<version>.zip
```

Copy the zip into the server's `Mods/` folder. The server must run Vintage Story 1.22.7 or newer: `modinfo.json` declares it as the minimum game version, so an older server reports the mod as needing a newer game instead of failing in some less obvious way.

### Versions and releases

The mod's version lives in one place, `"version"` in `modinfo.json`. The game reads it from there, and the build takes it from there for the assembly and the zip's name. It's bumped by hand, since only a person can judge whether a change is a fix or a feature, but CI makes sure it isn't forgotten:

- **On a pull request** that changes anything that goes into the zip (`src/`, `modinfo.json`, `CivSim.csproj`, or `web/internal/factions/heraldry.json`, which the mod embeds), the **Mod version** check fails unless the version has gone up. Changes to docs and tests don't count.
- **On merge to `main`**, a new version is released automatically: the **Mod release** job publishes a GitHub release `mod-v<version>` with `civsim_<version>.zip` attached. Pushes that don't change the version leave the releases alone.

Download a released zip from the repository's Releases page.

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
| `Realm` | always open | The playthrough's name and when it's open. See [The realm and its sessions](#the-realm-and-its-sessions). |

Admin commands (need the `controlserver` privilege): `/civsim status` and `/civsim flush`, plus `/civsim exiles` and `/civsim pardon <player>` (see [Exile](#exile)).

### The realm and its sessions

The `Realm` section names the playthrough and sets when it's open. Players can only be in the world while a session runs: outside one, a joining player is turned away with when the next session starts, and when a session ends, everyone online is sent away with the same message. They're warned in chat beforehand. Players with the `joinanytime` privilege come and go as they like; admins have it automatically, and it can be granted to other roles.

```json
"Realm": {
  "Name": "December 2026",
  "TimeZone": "America/Chicago",
  "Start": "2026-12-01",
  "End": "2027-01-01",
  "Schedules": [
    { "DaysOfWeek": ["MON", "TUE"], "At": "19:00", "Duration": "4h" },
    { "DaysOfWeek": ["SAT"], "At": "15:00", "Duration": "8h" },
    { "DaysOfMonth": [29, 30, 31], "At": "19:00", "Duration": "4h" }
  ],
  "WarnMinutesBefore": [60, 15, 5, 1],
  "ExileDuration": "1h"
}
```

| Key | Default | Meaning |
|---|---|---|
| `Name` | `""` | The playthrough's name. The stats site shows it in place of the world's name. |
| `TimeZone` | `"UTC"` | IANA time zone the schedules and dates are read in. On NixOS the server needs `TZDIR` set (e.g. to `/etc/zoneinfo`) for .NET to find the zone database. |
| `Start` | `""` | No session before this. A date (`2026-12-01`, meaning midnight in `TimeZone`), a local time (`2026-12-01T19:00`), or an instant with an offset (`2026-12-01T19:00:00-06:00`). Empty means no bound. |
| `End` | `""` | No session runs past this; a session that would is cut short. Same forms as `Start`, and exclusive: `2027-01-01` means the realm runs through December 31. |
| `Schedules` | `[]` | Recurring sessions. Each runs on `DaysOfWeek` (`"MON"` or `"Monday"`) and/or `DaysOfMonth` (1 to 31): a day in either list counts, and with neither, every day does. `At` is when it starts, as a 24-hour time (`"19:00"`), and `Duration` is how long it lasts (`4h`, `90m`, `1h30m`). For several start times a day, add a schedule for each. Overlapping sessions merge into one. |
| `WarnMinutesBefore` | `[60, 15, 5, 1]` | When to warn players before a session ends. `[]` turns warnings off. |
| `ExileDuration` | `""` | How long a player who dies is exiled, in session time: `1h`, `90m`. Empty turns exile off. See [Exile](#exile). |

With no schedules the realm is open throughout its bounds, and with no bounds either (the default), it's always open and nothing is enforced. If the section is invalid (an unknown time zone, a day that doesn't exist), the server log says what's wrong and **the realm stays open**, so a typo can't lock everyone out.

Anyone can type `/realm` in game to see whether the realm is open, its next sessions, its schedule, and the exile for dying.

### Exile

With an `ExileDuration`, death costs a player time in the realm. A few seconds after dying, they're sent away with when they may return, and they're turned away until then.

The exile is counted in **session time**: only time the realm is open counts. A player who dies 30 minutes before a session ends with a one-hour exile misses the rest of that session and the first 30 minutes of the next. So an exile always costs the same amount of play, however the sessions fall. In a realm with no schedule, session time is just real time.

- **Every death counts:** other players, creatures, falls, hunger.
- **The `joinanytime` privilege spares a player exile,** as it spares them the schedule. Admins have it automatically.
- **The mod keeps only when each player died,** in the world save (key `civsim:exiles`). When they may return is worked out from that and the schedule, so changing the schedule or `ExileDuration` applies to exiles already running. A new world starts with no exiles.

Admins (`controlserver`) can see who's in exile with `/civsim exiles`, and end an exile early with `/civsim pardon <player>`, for example after a death to a glitch. Pardon works for players who are offline.

The mod enforces the schedule itself, so it holds whether or not the stats backend is reachable. It reports the schedule to the backend at startup and hourly (`realm_schedule`), and the site shows it on the realm's Sessions page.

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
| `player_leave` | ✓ | `reason` (`disconnect`, `server_stop`, `session_end` when a session ended, or `exiled` when sent away after dying), `session_seconds`. A player turned away at the door gets no `player_join` or `player_leave`. |
| `player_respawn` | ✓ | none |
| `player_death` | victim | `damage_source`, `damage_type`, `pvp` (bool), `killer_entity_code`?, `killer_player` `{uid,name}`?, `source_entity_code`? (a projectile etc.) |
| `creature_killed` | killer | `entity_code`, `entity_id`, `damage_source`, `damage_type`, `source_entity_code`? |
| `block_placed` | ✓ | `block_code`, `replaced_block_code` |
| `block_broken` | ✓ | `block_code`, `held_item_code` (whatever was in hand, not necessarily a tool) |
| `chat_message` | ✓ | `channel_id`, `length`, `message` (only with `IncludeChatContent`). Both are for the typed text only, without the game's `<strong>Name:</strong>` prefix. |
| `player_snapshot` | ✓ | `game_mode`, `health`, `max_health`, `saturation`, `groups` (sent periodically). `groups` is the player's current group memberships, `[{"uid": 3, "name": "The Iron Pact", "level": "owner", "primary_color": "gules", "secondary_color": "or", "crest": "swords", "motto": "Steel before silver"}]`, where `level` is `owner`, `op` or `member`, and the heraldry fields (set with `/faction`) are omitted when unset. It's an empty list when the player is in no group. |
| `realm_schedule` | none | Sent at startup and hourly. `realm` (the configured name, or null), `enforced` (false when there's no schedule or it's invalid), `time_zone`, `starts_at`, `ends_at`, `schedules` `[{"days_of_week": ["MON", "TUE"], "days_of_month": [], "at": "19:00", "duration_minutes": 240, "description": "Mondays and Tuesdays at 7:00 PM"}]`, and `sessions` `[{"starts_at": …, "ends_at": …}]`: the running and coming sessions for the next six weeks, merged and cut to the bounds. Fields after `enforced` are omitted when the config is invalid. |

`damage_source` and `damage_type` are the game's `EnumDamageSource` and `EnumDamageType` names
(`Player`, `Entity`, `Fall`, `Drown`, …; `BluntAttack`, `PiercingAttack`, `Fire`, …).
Block, item and entity codes are full asset codes such as `game:rock-granite` or `game:wolf-male`.
