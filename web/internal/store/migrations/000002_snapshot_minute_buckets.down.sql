-- Restores the schema only; samples dropped by the up migration are gone.
ALTER TABLE player_snapshots DROP CONSTRAINT player_snapshots_pkey;
ALTER TABLE player_snapshots ADD PRIMARY KEY (world_id, player_uid, captured_at);
ALTER TABLE player_snapshots DROP COLUMN bucket;
