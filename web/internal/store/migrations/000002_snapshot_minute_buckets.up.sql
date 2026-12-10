-- Keep one player snapshot per minute (the latest sample in it) instead of every sample. The mod
-- samples every 5s for live views; stored history doesn't need that resolution, and at 5s it is
-- 12x the rows. captured_at stays the real time of the sample that was kept.
ALTER TABLE player_snapshots ADD COLUMN bucket timestamptz;
UPDATE player_snapshots SET bucket = date_trunc('minute', captured_at);

-- Collapse existing rows to the latest per player per minute.
DELETE FROM player_snapshots s
USING player_snapshots newer
WHERE s.world_id = newer.world_id
  AND s.player_uid = newer.player_uid
  AND s.bucket = newer.bucket
  AND s.captured_at < newer.captured_at;

ALTER TABLE player_snapshots ALTER COLUMN bucket SET NOT NULL;
ALTER TABLE player_snapshots DROP CONSTRAINT player_snapshots_pkey;
ALTER TABLE player_snapshots ADD PRIMARY KEY (world_id, player_uid, bucket);
