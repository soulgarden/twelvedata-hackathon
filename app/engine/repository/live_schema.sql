-- A rule removed through HTTP still owns receipts queued before its deletion.
-- Existing rules start at migration, the earliest known activation boundary.
ALTER TABLE engine_rules
    ADD COLUMN IF NOT EXISTS created_at timestamptz DEFAULT statement_timestamp(),
    ADD COLUMN IF NOT EXISTS deleted_at timestamptz,
    ADD COLUMN IF NOT EXISTS created_revision bigint NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS deleted_revision bigint;
-- New real rules have no confirmed daily activation until after COMMIT.
-- Upgrade the original NOT NULL column without rewriting known timestamps.
ALTER TABLE engine_rules ALTER COLUMN created_at DROP NOT NULL;
CREATE INDEX IF NOT EXISTS engine_pending_activation_idx ON engine_rules (created_revision)
    WHERE created_at IS NULL;
-- Revision 1 represents the active set at upgrade. Already retired rules
-- remain available to legacy receipts, but no new receipt can target them.
UPDATE engine_rules SET deleted_revision = 1
WHERE deleted_at IS NOT NULL AND deleted_revision IS NULL;
ALTER TABLE engine_rule_symbols
    ADD COLUMN IF NOT EXISTS daily_date date,
    ADD COLUMN IF NOT EXISTS daily_fields jsonb;

CREATE TABLE IF NOT EXISTS engine_live_revision (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision bigint NOT NULL CHECK (revision > 0)
);
INSERT INTO engine_live_revision (revision) VALUES (1) ON CONFLICT DO NOTHING;

-- A committed receipt has exactly one durable identity, even after processing.
-- The writer preserves input order, including ties in the receipt clock.
CREATE TABLE IF NOT EXISTS engine_live_ticks (
    sequence bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id text NOT NULL UNIQUE,
    symbol text NOT NULL,
    price double precision NOT NULL,
    received_ns bigint NOT NULL,
    provider_minute timestamptz NOT NULL,
    gap boolean NOT NULL,
    -- NULL is still in the inbox. Corrections stay separate from ordinary prices.
    is_correction boolean
);
ALTER TABLE engine_live_ticks
    ADD COLUMN IF NOT EXISTS rule_revision bigint NOT NULL DEFAULT 0 CHECK (rule_revision >= 0);
CREATE INDEX IF NOT EXISTS engine_inbox_idx ON engine_live_ticks (sequence)
    WHERE is_correction IS NULL;

-- A correction can advance the consumer and signal a gap without changing price.
ALTER TABLE engine_last_ticks
    ADD COLUMN IF NOT EXISTS live_sequence bigint,
    ADD COLUMN IF NOT EXISTS live_minute timestamptz,
    ADD COLUMN IF NOT EXISTS live_gap boolean NOT NULL DEFAULT false;

-- One provider allowance shared by every caller and retained across restarts.
CREATE TABLE IF NOT EXISTS engine_credits (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    minute timestamptz NOT NULL,
    used integer NOT NULL
);
INSERT INTO engine_credits (minute, used) VALUES ('-infinity', 0)
ON CONFLICT DO NOTHING;
