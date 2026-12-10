-- A world is one playthrough: a fresh Vintage Story save. Every stat is namespaced by world_id,
-- so one instance of this service can take events from several servers at once, and a server
-- reset starts a new world without touching the previous one's stats. world_id is the
-- savegame's own identifier, so it changes on reset with no configuration.
CREATE TABLE worlds (
    world_id      text PRIMARY KEY,
    -- Groups the worlds one server has run over time (from the mod's ServerId config).
    server_id     text NOT NULL,
    -- Human name for the playthrough, e.g. "December 2026". Nothing sets it yet; edit by hand.
    label         text,
    world_name    text,
    seed          bigint,
    game_version  text,
    mod_version   text,
    first_seen_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX worlds_server_id_idx ON worlds (server_id);

-- Players are global: the same account can play in many worlds. name is the latest seen.
CREATE TABLE players (
    player_uid    text PRIMARY KEY,
    name          text NOT NULL,
    first_seen_at timestamptz NOT NULL,
    last_seen_at  timestamptz NOT NULL
);

CREATE TABLE world_players (
    world_id        text NOT NULL REFERENCES worlds,
    player_uid      text NOT NULL REFERENCES players,
    -- From player_first_join. Null if the player joined before this service saw the world.
    first_joined_at timestamptz,
    first_seen_at   timestamptz NOT NULL,
    last_seen_at    timestamptz NOT NULL,
    PRIMARY KEY (world_id, player_uid)
);

-- Every event id ever accepted. The mod delivers at least once (it retries a batch whose
-- response it never saw), and counters are increments, so a replayed batch would double-count
-- without this gate. Rows can be pruned after a few days: the mod never retries for that long.
CREATE TABLE ingested_events (
    event_id    text PRIMARY KEY,
    world_id    text NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ingested_events_received_at_idx ON ingested_events (received_at);

-- Counters: per-minute buckets of things players do constantly. subject is the block or creature
-- code ('' when the action has none); sum over it for per-action totals.
CREATE TABLE player_action_counts (
    world_id   text NOT NULL REFERENCES worlds,
    player_uid text NOT NULL REFERENCES players,
    action     text NOT NULL,
    subject    text NOT NULL DEFAULT '',
    bucket     timestamptz NOT NULL,
    count      bigint NOT NULL,
    PRIMARY KEY (world_id, player_uid, action, subject, bucket)
);
-- Leaderboards and server-wide activity: "all block_broken in this world over time".
CREATE INDEX player_action_counts_world_action_idx ON player_action_counts (world_id, action, bucket);

-- Discrete events, one table each, every occurrence kept. They share these columns:
--   event_id        the mod's event id
--   occurred_at     real time (UTC)
--   game_total_days in-game calendar days since world creation
--   x, y, z, dimension  absolute world coordinates (the in-game HUD is relative to map centre)

CREATE TABLE player_joins (
    event_id        text PRIMARY KEY,
    world_id        text NOT NULL REFERENCES worlds,
    player_uid      text NOT NULL REFERENCES players,
    occurred_at     timestamptz NOT NULL,
    game_total_days double precision,
    x double precision, y double precision, z double precision, dimension integer,
    role            text
);
CREATE INDEX player_joins_world_player_idx ON player_joins (world_id, player_uid, occurred_at);

CREATE TABLE player_leaves (
    event_id        text PRIMARY KEY,
    world_id        text NOT NULL REFERENCES worlds,
    player_uid      text NOT NULL REFERENCES players,
    occurred_at     timestamptz NOT NULL,
    game_total_days double precision,
    x double precision, y double precision, z double precision, dimension integer,
    reason          text,
    -- Real-time length of the session this leave ends; sum it for playtime.
    session_seconds double precision
);
CREATE INDEX player_leaves_world_player_idx ON player_leaves (world_id, player_uid, occurred_at);

-- All player deaths. PvP kills are the rows with killer_player_uid set.
CREATE TABLE player_deaths (
    event_id           text PRIMARY KEY,
    world_id           text NOT NULL REFERENCES worlds,
    player_uid         text NOT NULL REFERENCES players,
    occurred_at        timestamptz NOT NULL,
    game_total_days    double precision,
    x double precision, y double precision, z double precision, dimension integer,
    damage_source      text,
    damage_type        text,
    pvp                boolean NOT NULL DEFAULT false,
    killer_player_uid  text REFERENCES players,
    killer_entity_code text,
    -- The projectile or other intermediate entity, when it differs from the killer.
    source_entity_code text
);
CREATE INDEX player_deaths_world_player_idx ON player_deaths (world_id, player_uid, occurred_at);
CREATE INDEX player_deaths_world_killer_idx ON player_deaths (world_id, killer_player_uid, occurred_at)
    WHERE killer_player_uid IS NOT NULL;

CREATE TABLE player_respawns (
    event_id        text PRIMARY KEY,
    world_id        text NOT NULL REFERENCES worlds,
    player_uid      text NOT NULL REFERENCES players,
    occurred_at     timestamptz NOT NULL,
    game_total_days double precision,
    x double precision, y double precision, z double precision, dimension integer
);
CREATE INDEX player_respawns_world_player_idx ON player_respawns (world_id, player_uid, occurred_at);

CREATE TABLE server_lifecycle_events (
    event_id        text PRIMARY KEY,
    world_id        text NOT NULL REFERENCES worlds,
    occurred_at     timestamptz NOT NULL,
    game_total_days double precision,
    kind            text NOT NULL CHECK (kind IN ('start', 'stop')),
    game_version    text
);
CREATE INDEX server_lifecycle_events_world_idx ON server_lifecycle_events (world_id, occurred_at);

-- Gauges: periodically sampled player state, kept as a full timeseries (one row per player per
-- mod PlayerSnapshotIntervalSeconds, 60s by default).
CREATE TABLE player_snapshots (
    world_id        text NOT NULL REFERENCES worlds,
    player_uid      text NOT NULL REFERENCES players,
    captured_at     timestamptz NOT NULL,
    event_id        text NOT NULL UNIQUE,
    game_total_days double precision,
    x double precision, y double precision, z double precision, dimension integer,
    game_mode       text,
    health          double precision,
    max_health      double precision,
    saturation      double precision,
    PRIMARY KEY (world_id, player_uid, captured_at)
);
