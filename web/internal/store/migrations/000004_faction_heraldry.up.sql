-- Faction heraldry chosen in game with /faction by the group's leader. Colours and crest are
-- names from internal/factions/heraldry.json (the site resolves them, ignoring unknown names);
-- the motto is free text, capped at 80 characters. Mirrored from snapshots like the name: the
-- newest snapshot wins, and NULL means unset.
ALTER TABLE player_groups
    ADD COLUMN primary_color   text,
    ADD COLUMN secondary_color text,
    ADD COLUMN crest           text,
    ADD COLUMN motto           text;
