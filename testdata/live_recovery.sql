-- NULL is still pending. Only the original rule revision can prove recovery.
SELECT symbol, received_ns
FROM engine_live_ticks
WHERE sequence > $1 AND received_ns >= $2
  AND rule_revision = $3 AND symbol = ANY($4::text[])
  AND is_correction IS FALSE
ORDER BY sequence
LIMIT 1;
