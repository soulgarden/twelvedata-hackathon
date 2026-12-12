-- Simulate a host clock that was ahead before the migration.
UPDATE engine_live_ticks
SET received_ns = extract(epoch FROM clock_timestamp() + interval '1 day') * 1e9;
