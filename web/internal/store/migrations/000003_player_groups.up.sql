-- Vintage Story player groups, shown on the site as factions. Group ids are per save, so groups
-- are namespaced by world like everything else.
CREATE TABLE player_groups (
    world_id      text    NOT NULL REFERENCES worlds,
    group_uid     integer NOT NULL,
    -- Latest name seen; groups can be renamed.
    name          text    NOT NULL,
    first_seen_at timestamptz NOT NULL,
    last_seen_at  timestamptz NOT NULL,
    PRIMARY KEY (world_id, group_uid)
);

-- Current membership, mirrored from the latest player_snapshot that listed the player's groups.
-- It is state, not history: each newer snapshot replaces the player's rows. Offline players keep
-- their last known memberships. A group with no rows here has no members (e.g. disbanded).
CREATE TABLE player_group_members (
    world_id   text    NOT NULL,
    group_uid  integer NOT NULL,
    player_uid text    NOT NULL REFERENCES players,
    -- owner is the group's leader; op an officer.
    level      text    NOT NULL CHECK (level IN ('owner', 'op', 'member')),
    PRIMARY KEY (world_id, group_uid, player_uid),
    FOREIGN KEY (world_id, group_uid) REFERENCES player_groups
);
CREATE INDEX player_group_members_player_idx ON player_group_members (world_id, player_uid);

-- When the stored memberships were observed, so an older snapshot arriving late (a retried
-- batch) can't overwrite a newer membership list.
ALTER TABLE world_players ADD COLUMN groups_observed_at timestamptz;
