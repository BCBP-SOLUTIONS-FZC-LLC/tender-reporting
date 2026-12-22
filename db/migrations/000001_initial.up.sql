-- Tender Reporting Service read model (LLD §3), roles and grants (LLD §6.1) and the SECURITY DEFINER functions
-- (LLD §2.3 item 4.1, §7.1 item 2). The platform-events migration runs first and creates processed_events, the inbox of
-- both queues; this file adds its grants.

CREATE EXTENSION IF NOT EXISTS btree_gin;

-- LLD §3.1. created_at is the one column beyond the LLD: reporting_gauges needs the time a tenant began seeding.
CREATE TABLE tenant_state (
  tenant_id             uuid        PRIMARY KEY,
  current_generation    int         NOT NULL DEFAULT 1,
  rebuilding_generation int,
  next_generation       int         NOT NULL DEFAULT 2,
  rebuild_requested_at  timestamptz,
  rebuild_lease_until   timestamptz,
  restore_cutoff        timestamptz,
  seeded_at             timestamptz,
  last_applied_at       timestamptz,
  deleted_at            timestamptz,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT tenant_state_rebuilding_above_current CHECK (rebuilding_generation > current_generation)
);

-- LLD §3.2.
CREATE TABLE rm_tender (
  tenant_id                uuid        NOT NULL,
  generation               int         NOT NULL,
  tender_id                uuid        NOT NULL,
  state                    text,
  held_from_state          text,
  state_changed_at         timestamptz,
  terminal_at              timestamptz,
  state_seq                bigint      NOT NULL DEFAULT 0,
  client_id                uuid,
  bd_owner_user_id         uuid,
  sector                   text,
  region                   text,
  estimated_value          numeric(18,2),
  estimated_value_currency text,
  submission_deadline      timestamptz,
  details_seq              bigint      NOT NULL DEFAULT 0,
  received_at              timestamptz,
  shared_department_ids    uuid[]      NOT NULL DEFAULT '{}',
  departments_version      bigint      NOT NULL DEFAULT 0,
  departments_seq          bigint      NOT NULL DEFAULT 0,
  restricted               boolean     NOT NULL DEFAULT false,
  updated_at               timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, generation, tender_id)
);
CREATE INDEX rm_tender_state_idx ON rm_tender (tenant_id, generation, state);
CREATE INDEX rm_tender_restricted_idx ON rm_tender (tenant_id, generation) WHERE restricted;

-- LLD §3.3.
CREATE TABLE rm_deliverable (
  tenant_id                   uuid        NOT NULL,
  generation                  int         NOT NULL,
  deliverable_id              uuid        NOT NULL,
  tender_id                   uuid        NOT NULL,
  stage_id                    uuid,
  package_id                  uuid,
  deliverable_key             text,
  owning_department_id        uuid,
  contributing_department_ids uuid[]      NOT NULL DEFAULT '{}',
  state                       text        NOT NULL,
  prepare_node_key            text,
  review_node_key             text,
  approve_node_key            text,
  owner_user_id               uuid,
  due_at                      timestamptz,
  record_version              bigint,
  occurred_at                 timestamptz NOT NULL,
  seq                         bigint      NOT NULL,
  PRIMARY KEY (tenant_id, generation, deliverable_id)
);
CREATE INDEX rm_deliverable_tender_idx ON rm_deliverable (tenant_id, generation, tender_id);
CREATE INDEX rm_deliverable_stage_idx ON rm_deliverable (tenant_id, generation, stage_id);
CREATE INDEX rm_deliverable_owner_idx ON rm_deliverable (tenant_id, generation, owning_department_id);
CREATE INDEX rm_deliverable_contributor_idx ON rm_deliverable USING gin (tenant_id, generation, contributing_department_ids);

-- LLD §3.4.
CREATE TABLE rm_section (
  tenant_id      uuid        NOT NULL,
  generation     int         NOT NULL,
  section_id     uuid        NOT NULL,
  tender_id      uuid        NOT NULL,
  deliverable_id uuid        NOT NULL,
  section_state  text        NOT NULL,
  occurred_at    timestamptz NOT NULL,
  seq            bigint      NOT NULL,
  PRIMARY KEY (tenant_id, generation, section_id)
);
CREATE INDEX rm_section_deliverable_idx ON rm_section (tenant_id, generation, deliverable_id);

-- LLD §3.5.
CREATE TABLE rm_record (
  tenant_id      uuid        NOT NULL,
  generation     int         NOT NULL,
  record_id      uuid        NOT NULL,
  record_type    text        NOT NULL,
  tender_id      uuid        NOT NULL,
  deliverable_id uuid,
  kind           text,
  state          text,
  occurred_at    timestamptz NOT NULL,
  seq            bigint      NOT NULL,
  PRIMARY KEY (tenant_id, generation, record_id),
  CONSTRAINT rm_record_type_check CHECK (record_type IN ('submission', 'response', 'decision', 'approval'))
);
CREATE INDEX rm_record_submission_idx ON rm_record (tenant_id, generation, tender_id, occurred_at)
  WHERE record_type = 'submission' AND kind = 'main_offer';

-- LLD §3.6.
CREATE TABLE rm_outcome (
  tenant_id            uuid          NOT NULL,
  generation           int           NOT NULL,
  outcome_id           uuid          NOT NULL,
  tender_id            uuid          NOT NULL,
  final_state          text          NOT NULL,
  client_id            uuid,
  sector               text,
  region               text,
  currency             text,
  reason_category      text,
  estimated_value      numeric(18,2),
  awarded_value        numeric(18,2),
  bid_cost_hours       numeric(9,2),
  bid_cost_amount      numeric(18,2),
  bid_cost_currency    text,
  bid_cost_by_category jsonb         NOT NULL DEFAULT '{}',
  withdrawn_by         text,
  submitted_at         timestamptz,
  closed_on            date          NOT NULL,
  competitors          jsonb         NOT NULL DEFAULT '[]',
  restricted           boolean       NOT NULL DEFAULT false,
  record_version       bigint        NOT NULL,
  seq                  bigint        NOT NULL,
  PRIMARY KEY (tenant_id, generation, outcome_id)
);
CREATE UNIQUE INDEX rm_outcome_tender_uq ON rm_outcome (tenant_id, generation, tender_id);
CREATE INDEX rm_outcome_closed_idx ON rm_outcome (tenant_id, generation, closed_on);
CREATE INDEX rm_outcome_submitted_idx ON rm_outcome (tenant_id, generation, submitted_at);

-- LLD §3.7.
CREATE TABLE rm_task (
  tenant_id        uuid        NOT NULL,
  generation       int         NOT NULL,
  task_id          uuid        NOT NULL,
  tender_id        uuid        NOT NULL,
  stage_id         uuid        NOT NULL,
  node_key         text        NOT NULL,
  department_id    uuid        NOT NULL,
  deliverable_id   uuid,
  assignee_user_ids uuid[]     NOT NULL DEFAULT '{}',
  -- Who reassignments replaced, each with the holder who has their place now (LLD §2.2 item 8).
  replaced_user_ids jsonb      NOT NULL DEFAULT '{}',
  lead_user_id     uuid,
  due_at           timestamptz,
  ended_at         timestamptz,
  end_reason       text,
  PRIMARY KEY (tenant_id, generation, task_id)
);
CREATE INDEX rm_task_open_idx ON rm_task (tenant_id, generation, tender_id) WHERE ended_at IS NULL;
CREATE INDEX rm_task_assignee_idx ON rm_task USING gin (tenant_id, generation, assignee_user_ids) WHERE ended_at IS NULL;
CREATE INDEX rm_task_node_idx ON rm_task (tenant_id, generation, tender_id, stage_id, node_key);
CREATE INDEX rm_task_department_idx ON rm_task (tenant_id, generation, department_id, due_at, task_id) WHERE ended_at IS NULL;

-- LLD §3.8.
CREATE TABLE rm_exchange_rates (
  tenant_id        uuid        NOT NULL,
  generation       int         NOT NULL,
  base_currency    text,
  rates            jsonb       NOT NULL DEFAULT '[]',
  settings_version bigint      NOT NULL,
  updated_at       timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, generation)
);

-- Row-level security (LLD §6.1 item 2): enabled and forced on every table except the library's inbox.
DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['tenant_state', 'rm_tender', 'rm_deliverable', 'rm_section', 'rm_record', 'rm_outcome',
                           'rm_task', 'rm_exchange_rates']
  LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format($p$CREATE POLICY tenant_isolation ON %I
      USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
      WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)$p$, t);
  END LOOP;
END $$;

-- Roles are cluster-wide, so each is created only when absent (LLD §6.1 item 3).
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'tr_migrator') THEN CREATE ROLE tr_migrator NOSUPERUSER NOBYPASSRLS LOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'tr_app') THEN CREATE ROLE tr_app NOSUPERUSER NOBYPASSRLS LOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'tr_worker') THEN CREATE ROLE tr_worker NOSUPERUSER NOBYPASSRLS LOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'tr_system') THEN CREATE ROLE tr_system NOSUPERUSER BYPASSRLS NOLOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'tr_tenant_delete') THEN CREATE ROLE tr_tenant_delete NOSUPERUSER NOBYPASSRLS NOLOGIN; END IF;
END $$;

-- The API reaches the deletion role only through SET LOCAL ROLE. Where the platform's role setup made the roles it
-- also made this membership, and the migration role may not grant it again (LLD §6.1 item 3).
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_auth_members WHERE roleid = 'tr_tenant_delete'::regrole AND member = 'tr_app'::regrole) THEN
    GRANT tr_tenant_delete TO tr_app WITH INHERIT FALSE, SET TRUE;
  END IF;
END $$;

GRANT USAGE ON SCHEMA public TO tr_app, tr_worker, tr_system, tr_tenant_delete;

GRANT SELECT ON rm_tender, rm_deliverable, rm_section, rm_record, rm_outcome, rm_task, rm_exchange_rates TO tr_app;
GRANT SELECT, INSERT, UPDATE ON tenant_state TO tr_app;

GRANT SELECT, INSERT, UPDATE, DELETE ON tenant_state, rm_tender, rm_deliverable, rm_section, rm_record, rm_outcome,
  rm_task, rm_exchange_rates TO tr_worker;

GRANT SELECT, DELETE ON rm_tender, rm_deliverable, rm_section, rm_record, rm_outcome, rm_task, rm_exchange_rates TO tr_tenant_delete;
GRANT SELECT, INSERT, UPDATE ON tenant_state TO tr_tenant_delete;

-- The two functions read and update across tenants as their owner and return tenant ids and counts only.
GRANT SELECT, UPDATE ON tenant_state TO tr_system;

-- LLD §2.3 item 4.1: claim a tenant with no deleted_at whose lease is free and that has a request, or whose rebuilding
-- generation's lease expired. SKIP LOCKED hands a tenant a second caller holds to nobody.
CREATE FUNCTION claim_rebuild_requests(p_lease_seconds int, p_max int) RETURNS TABLE (tenant_id uuid)
LANGUAGE sql VOLATILE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  WITH due AS (
    SELECT s.tenant_id FROM tenant_state s
    WHERE s.deleted_at IS NULL
      AND ((s.rebuild_requested_at IS NOT NULL AND (s.rebuild_lease_until IS NULL OR s.rebuild_lease_until <= now()))
        OR (s.rebuilding_generation IS NOT NULL AND s.rebuild_lease_until <= now()))
    ORDER BY s.rebuild_requested_at NULLS LAST, s.tenant_id
    LIMIT p_max
    FOR UPDATE SKIP LOCKED
  )
  UPDATE tenant_state t
     SET rebuild_lease_until = now() + make_interval(secs => p_lease_seconds),
         rebuild_requested_at = NULL,
         rebuilding_generation = t.next_generation,
         next_generation = t.next_generation + 1,
         updated_at = now()
    FROM due
   WHERE t.tenant_id = due.tenant_id
  RETURNING t.tenant_id
$$;

-- LLD §7.1 item 2: the count of seeding tenants (never flipped, not deleted) and the age of the oldest.
CREATE FUNCTION reporting_gauges() RETURNS TABLE (seeding_tenants bigint, oldest_seeding_age_seconds double precision)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT count(*), COALESCE(EXTRACT(EPOCH FROM now() - min(s.created_at)), 0)::double precision
  FROM tenant_state s WHERE s.seeded_at IS NULL AND s.deleted_at IS NULL
$$;

REVOKE EXECUTE ON FUNCTION claim_rebuild_requests(int, int), reporting_gauges() FROM PUBLIC;
-- Granted while the migration role still owns the functions.
GRANT EXECUTE ON FUNCTION claim_rebuild_requests(int, int), reporting_gauges() TO tr_worker;
-- A new owner needs CREATE on the schema, unless the migration role is a superuser; tr_system holds it only for this.
GRANT CREATE ON SCHEMA public TO tr_system;
ALTER FUNCTION claim_rebuild_requests(int, int) OWNER TO tr_system;
ALTER FUNCTION reporting_gauges() OWNER TO tr_system;
REVOKE CREATE ON SCHEMA public FROM tr_system;

-- The inbox: the platform migration ran first. The consumers write it in the effect transaction, and the prune job
-- deletes its old rows. It carries no tenant and no row-level security.
DO $$
BEGIN
  IF to_regclass('processed_events') IS NULL THEN
    RAISE EXCEPTION 'the platform-events migration must run before the service migration';
  END IF;
END $$;

GRANT SELECT, INSERT, DELETE ON processed_events TO tr_worker;
