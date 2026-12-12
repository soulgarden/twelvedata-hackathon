SELECT symbol, price, tick_at, live_minute, live_gap
FROM engine_last_ticks WHERE symbol = ANY($1) AND live_sequence IS NOT NULL;
