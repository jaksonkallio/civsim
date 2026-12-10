-- A realm's schedule: when its sessions run, as the mod's config sets it. The mod enforces it
-- and reports it at startup and hourly; this keeps the latest report per world. The realm's name
-- goes to worlds.label.
CREATE TABLE realm_schedules (
    world_id    text PRIMARY KEY REFERENCES worlds,
    -- When the mod sent the report this row holds. An older report arriving late is ignored.
    reported_at timestamptz NOT NULL,
    -- False when the realm has no schedule, or the mod found it invalid: the realm is open.
    enforced    boolean NOT NULL,
    -- IANA zone the schedule is written in, e.g. America/Chicago.
    time_zone   text,
    -- The realm's bounds: no session before starts_at or past ends_at. Null: unbounded.
    starts_at   timestamptz,
    ends_at     timestamptz,
    -- [{"days_of_week": ["MON", "TUE"], "days_of_month": [], "at": "19:00", "duration_minutes": 240, "description": "Mondays and Tuesdays at 7:00 PM"}]
    schedules   jsonb NOT NULL DEFAULT '[]'
);

-- Sessions, as scheduled. Each report replaces the running and coming ones (a schedule may have
-- changed) and leaves past ones be, so this keeps the realm's history of sessions.
CREATE TABLE realm_sessions (
    world_id  text NOT NULL REFERENCES worlds,
    starts_at timestamptz NOT NULL,
    -- Null: open-ended (a realm with a start and no end, and no schedule).
    ends_at   timestamptz,
    PRIMARY KEY (world_id, starts_at)
);
