SELECT symbol, price, tick_at FROM engine_eval_ticks WHERE symbol = $1 ORDER BY sequence;
