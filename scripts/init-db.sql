-- Local development bootstrap of the tender_reporting database (LLD §6.1).
--
-- Runs once, as the compose superuser (POSTGRES_USER=postgres), when the postgres volume is first created. The
-- superuser is the local migration role (tr_migrator in the environments). It creates the service's login roles with
-- local development passwords; the migration creates the same roles when absent (without passwords), the two NOLOGIN
-- roles tr_system and tr_tenant_delete included, and grants their privileges:
--
--   tr_app     API request handlers                   NOBYPASSRLS
--   tr_worker  worker pool and the inbox prune        NOBYPASSRLS
--
-- No role is a superuser: a superuser bypasses row-level security, so a pool connected as one would never exercise the
-- tenant policies, and the service refuses to start when a pool's role is not the one it expects (LLD §6.1 item 4).
-- The passwords match scripts/pgbouncer/userlist.txt and scripts/dev-secrets.sh.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'tr_app') THEN
    CREATE ROLE tr_app LOGIN PASSWORD 'devpassword' NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'tr_worker') THEN
    CREATE ROLE tr_worker LOGIN PASSWORD 'devpassword' NOSUPERUSER NOBYPASSRLS;
  END IF;
END
$$;

GRANT CONNECT ON DATABASE tender_reporting TO tr_app, tr_worker;
GRANT USAGE ON SCHEMA public TO tr_app, tr_worker;
