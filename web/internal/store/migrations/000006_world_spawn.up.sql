-- The world's default spawn, from server_start. The in-game HUD shows coordinates relative to
-- spawn, so the site uses it to turn absolute positions into "N blocks north of spawn". Unknown
-- (NULL) until a server_start arrives.
ALTER TABLE worlds
    ADD COLUMN spawn_x double precision,
    ADD COLUMN spawn_z double precision;
