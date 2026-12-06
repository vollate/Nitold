-- Official postgres entrypoint: executed once, on a new development volume.
-- Fixed loopback-only dev credentials. Never mount this in production.
BEGIN;
CREATE ROLE qi_app NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE nitold_app_login LOGIN PASSWORD 'nitold_dev_app' INHERIT
    NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS IN ROLE qi_app;
COMMIT;
