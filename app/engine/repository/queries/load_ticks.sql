SELECT symbol, price, tick_at FROM engine_last_ticks WHERE symbol = ANY($1);
