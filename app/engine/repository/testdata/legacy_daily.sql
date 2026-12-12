-- A completed daily close from before field snapshots were stored.
ALTER TABLE engine_rules ADD COLUMN created_at timestamptz NOT NULL DEFAULT '2020-01-01Z';
ALTER TABLE engine_rule_symbols ADD COLUMN daily_date date;
INSERT INTO engine_rules (rule_id, user_id, name, symbols, condition_json)
VALUES ('legacy', 'owner', 'daily', ARRAY['BTC/USD'],
        '{"left":{"indicator":{"name":"sma","interval":"1day","time_period":2}},"op":"gt","right":{"value":100}}');
INSERT INTO engine_rule_symbols (rule_id, symbol, latched, daily_date)
VALUES ('legacy', 'BTC/USD', true, '2020-01-02');
