-- Every faction (group) each player has ever been seen in, per world. player_group_members only
-- holds current membership, so a player who leaves a faction would otherwise leave no trace; this
-- is what the Fickle accolade (most distinct factions joined) counts. Rows are only ever added.
CREATE TABLE player_group_history (
    world_id      text        NOT NULL,
    group_uid     integer     NOT NULL,
    player_uid    text        NOT NULL REFERENCES players,
    first_seen_at timestamptz NOT NULL,
    PRIMARY KEY (world_id, player_uid, group_uid),
    FOREIGN KEY (world_id, group_uid) REFERENCES player_groups
);

-- Start the history from what's known now; memberships that ended before this point are lost.
INSERT INTO player_group_history (world_id, group_uid, player_uid, first_seen_at)
SELECT m.world_id, m.group_uid, m.player_uid, coalesce(wp.groups_observed_at, now())
FROM player_group_members m
JOIN world_players wp USING (world_id, player_uid);
