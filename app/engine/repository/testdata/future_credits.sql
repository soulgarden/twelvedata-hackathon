UPDATE engine_credits
SET minute = date_trunc('minute', clock_timestamp(), 'UTC') + interval '10 minutes', used = $1
RETURNING minute;
