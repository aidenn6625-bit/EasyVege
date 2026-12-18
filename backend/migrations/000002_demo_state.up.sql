-- EasyVege schema v2: state for the public demo's daily reset (DEMO_MODE=true).
-- One row records when the demo data was last reset, so the reset survives
-- restarts and Render's free-tier sleep: whichever server process wakes up
-- first after a reset time is due performs it, exactly once.
-- Harmless when DEMO_MODE is off: nothing reads or writes it.

BEGIN;

CREATE TABLE demo_state (
    id             SMALLINT    PRIMARY KEY DEFAULT 1 CHECK (id = 1),   -- exactly one row
    last_reset_at  TIMESTAMPTZ NOT NULL DEFAULT '1970-01-01 00:00:00+00' -- "never"
);

INSERT INTO demo_state (id) VALUES (1);

-- Same as step 1.3 of DEPLOYMENT.md: keep Supabase's Data API out of this table.
-- The Go API connects as the table owner, which bypasses RLS.
ALTER TABLE demo_state ENABLE ROW LEVEL SECURITY;

COMMIT;
