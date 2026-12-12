-- Keep rule input intact, including symbol order and the original JSON numbers.
CREATE TABLE IF NOT EXISTS engine_rules (
    rule_id text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    write_order bigint GENERATED ALWAYS AS IDENTITY,
    user_id text NOT NULL,
    name text NOT NULL,
    symbols text[] NOT NULL,
    condition_json json NOT NULL
);
CREATE INDEX IF NOT EXISTS engine_rules_user_idx ON engine_rules (user_id, write_order);

CREATE TABLE IF NOT EXISTS engine_rule_symbols (
    rule_id text REFERENCES engine_rules ON DELETE CASCADE,
    symbol text NOT NULL,
    latched boolean NOT NULL DEFAULT false,
    PRIMARY KEY (rule_id, symbol)
);
CREATE INDEX IF NOT EXISTS engine_rule_symbols_symbol_idx ON engine_rule_symbols (symbol);

-- Tick history outlives subscriptions. Event times may be finer than microseconds.
CREATE TABLE IF NOT EXISTS engine_last_ticks (
    symbol text PRIMARY KEY,
    price double precision NOT NULL,
    tick_at text NOT NULL
);

-- Retain injected ticks for replay. Equal timestamps are distinct observations.
CREATE TABLE IF NOT EXISTS engine_eval_ticks (
    sequence bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    symbol text NOT NULL,
    tick_at text NOT NULL,
    price double precision NOT NULL
);
CREATE INDEX IF NOT EXISTS engine_eval_ticks_symbol_idx ON engine_eval_ticks (symbol, sequence);

-- No rule foreign key here. Deleting a rule keeps the user's historical alerts.
CREATE TABLE IF NOT EXISTS engine_alerts (
    alert_id text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    write_order bigint GENERATED ALWAYS AS IDENTITY,
    user_id text NOT NULL,
    rule_id text NOT NULL,
    symbol text NOT NULL,
    triggered_at text NOT NULL,
    detected_at timestamptz NOT NULL,
    operand_values json NOT NULL
);
CREATE INDEX IF NOT EXISTS engine_alerts_user_idx ON engine_alerts (user_id, detected_at, write_order);
