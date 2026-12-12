-- Run once by the PostgreSQL entrypoint, connected to the engine database.
\getenv engine_password POSTGRES_ENGINE_PASSWORD
BEGIN;
SET LOCAL log_min_error_statement = 'panic';
CREATE ROLE engine LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION
    PASSWORD :'engine_password';
\unset engine_password
REVOKE ALL ON DATABASE engine FROM PUBLIC;
GRANT CONNECT ON DATABASE engine TO engine;
REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT USAGE, CREATE ON SCHEMA public TO engine;
COMMIT;
