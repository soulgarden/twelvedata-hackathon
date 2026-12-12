UPDATE engine_credits
SET minute = date_trunc('minute', clock_timestamp(), 'UTC') - interval '1 minute', used = 610
RETURNING minute + interval '1 minute';
