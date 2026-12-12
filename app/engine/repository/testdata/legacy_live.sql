-- Version before rule revisions. Both rules have a pending, pre-delete
-- receipt. Only the first rule is active at upgrade.
ALTER TABLE engine_rules ADD COLUMN created_at timestamptz NOT NULL DEFAULT '2026-01-01Z',
                         ADD COLUMN deleted_at timestamptz;
INSERT INTO engine_rules (rule_id, user_id, name, symbols, condition_json, deleted_at)
VALUES ('current', 'user', 'active', ARRAY['BTC/USD'],
        '{"left":{"price":{}},"op":"gt","right":{"value":100}}', NULL),
       ('old', 'user', 'retired', ARRAY['BTC/USD'],
        '{"left":{"price":{}},"op":"gt","right":{"value":100}}', '2026-01-03Z');
INSERT INTO engine_rule_symbols (rule_id, symbol)
SELECT rule_id, 'BTC/USD' FROM engine_rules;
CREATE TABLE engine_live_ticks (
    sequence bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id text NOT NULL UNIQUE, symbol text NOT NULL, price double precision NOT NULL,
    received_ns bigint NOT NULL, provider_minute timestamptz NOT NULL, gap boolean NOT NULL,
    is_correction boolean
);
INSERT INTO engine_live_ticks (event_id, symbol, price, received_ns, provider_minute, gap)
VALUES ('legacy', 'BTC/USD', 101, extract(epoch FROM timestamptz '2026-01-02Z') * 1e9,
        '2026-01-02Z', false);
