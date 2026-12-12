-- Fail once after both the daily update and the alert insert have succeeded.
CREATE SEQUENCE daily_attempt;
CREATE FUNCTION reject_daily_commit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nextval('daily_attempt') = 1 THEN
        RAISE EXCEPTION 'injected daily commit failure';
    END IF;
    RETURN NULL;
END;
$$;
CREATE CONSTRAINT TRIGGER reject_daily_commit AFTER INSERT ON engine_alerts
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_daily_commit();
