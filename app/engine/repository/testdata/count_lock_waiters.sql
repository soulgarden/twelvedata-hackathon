SELECT count(*) FROM pg_locks JOIN pg_stat_activity USING (pid)
WHERE application_name = current_schema() AND locktype = 'advisory' AND NOT granted;
