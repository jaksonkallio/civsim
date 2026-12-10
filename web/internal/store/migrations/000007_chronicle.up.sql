-- The Chronicle: a world's notable moments (arrivals, deaths, factions founded, titles changing
-- hands, milestones), shown on the site as a history feed.
--
-- This is a projection, not a source of truth: every entry is derived from the stats above, and
-- the whole table can be deleted and rebuilt from them with the same result (the service does so
-- by itself when the projection's version changes). entry_key is deterministic, e.g.
-- 'death:<event_id>' or 'hours:<player_uid>:100', so projecting a fact twice is a no-op.
CREATE TABLE chronicle_entries (
    world_id         text NOT NULL REFERENCES worlds,
    entry_key        text NOT NULL,
    kind             text NOT NULL,
    occurred_at      timestamptz NOT NULL,
    -- Who the entry is about, and the other party when there is one: the killer of a slain
    -- player, or the previous holder of a title.
    player_uid       text REFERENCES players,
    other_player_uid text REFERENCES players,
    group_uid        integer,
    -- Kind-specific: the accolade key, the creature that killed, how a death happened.
    subject          text NOT NULL DEFAULT '',
    detail           text NOT NULL DEFAULT '',
    value            double precision,
    PRIMARY KEY (world_id, entry_key)
);
CREATE INDEX chronicle_entries_world_time_idx ON chronicle_entries (world_id, occurred_at DESC, entry_key DESC);
-- For "has this rivalry over this title already been told recently?"
CREATE INDEX chronicle_entries_world_kind_subject_idx ON chronicle_entries (world_id, kind, subject, occurred_at);

-- How far the projection has got in each world. Titles are decided by replaying the standings at
-- fixed checkpoints; accolades_through is the last checkpoint replayed. version is the projection
-- logic's version: when the code's differs, the world's entries are rebuilt from scratch.
CREATE TABLE chronicle_progress (
    world_id          text PRIMARY KEY REFERENCES worlds,
    version           integer NOT NULL,
    accolades_through timestamptz
);

-- Checkpoints scan a world's snapshots by time (player_snapshots' key leads with the player).
CREATE INDEX player_snapshots_world_bucket_idx ON player_snapshots (world_id, bucket);
