SELECT pg_advisory_xact_lock(hashtext(current_schema()), hashtext('engine_schema'));
