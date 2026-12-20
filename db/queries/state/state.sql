-- name: GetTenantState :one
-- The tenant's generations, rebuild lease and deletion marker (LLD §3.1), as the rebuild status route reads them.
SELECT tenant_id, current_generation, rebuilding_generation, next_generation, rebuild_requested_at,
       rebuild_lease_until, restore_cutoff, seeded_at, last_applied_at, deleted_at
FROM tenant_state
WHERE tenant_id = $1;

-- name: ClaimRebuildRequests :many
-- Hands each due tenant to one runner under a fresh lease and a new rebuilding generation (LLD §2.3 item 4.1).
SELECT c.tenant_id::uuid FROM claim_rebuild_requests(@lease_seconds::int, @max_tenants::int) AS c(tenant_id);

-- name: ReportingGauges :one
-- The count of seeding tenants and the age of the oldest, across every tenant (LLD §7.1 item 2).
SELECT g.seeding_tenants::bigint AS seeding_tenants, g.oldest_seeding_age_seconds::float8 AS oldest_seeding_age_seconds
FROM reporting_gauges() AS g(seeding_tenants, oldest_seeding_age_seconds);

-- name: ExtendRebuildLease :execrows
-- Extends the lease of the rebuild that holds the generation; no row means the lease is lost or the tenant deleted
-- (LLD §2.3 items 4.2 and 7). An update of a non-key column takes no lock an event transaction waits for.
UPDATE tenant_state
SET rebuild_lease_until = now() + make_interval(secs => @lease_seconds::int), updated_at = now()
WHERE tenant_id = @tenant_id AND rebuilding_generation = @generation AND deleted_at IS NULL;

-- name: LockTenantStateForUpdate :one
-- The flip and the deletion marker lock the row exclusively, so each waits for every event transaction in flight, which
-- hold it under a key-share lock (LLD §2.3 item 3).
SELECT current_generation, rebuilding_generation, deleted_at
FROM tenant_state
WHERE tenant_id = @tenant_id
FOR UPDATE;

-- name: FlipGeneration :execrows
-- The rebuilding generation becomes current; the lease and the rebuilding generation clear, seeded_at is set on the first
-- flip, and last_applied_at rises to the newest export snapshot time when that is later (LLD §2.3 item 4.3).
UPDATE tenant_state
SET current_generation = rebuilding_generation,
    rebuilding_generation = NULL,
    rebuild_lease_until = NULL,
    seeded_at = COALESCE(seeded_at, now()),
    last_applied_at = GREATEST(last_applied_at, sqlc.narg(snapshot_at)::timestamptz),
    updated_at = now()
WHERE tenant_id = @tenant_id AND rebuilding_generation = @generation AND deleted_at IS NULL;

-- name: RequestRebuild :one
-- Records the request, creating the row of an unknown tenant, and raises the restore cutoff when a later one is given.
-- A deleted tenant matches nothing (LLD §2.3 item 4.1, §4.7).
INSERT INTO tenant_state (tenant_id, rebuild_requested_at, restore_cutoff)
VALUES (@tenant_id, now(), sqlc.narg(cutoff)::timestamptz)
ON CONFLICT (tenant_id) DO UPDATE
SET rebuild_requested_at = COALESCE(tenant_state.rebuild_requested_at, now()),
    restore_cutoff = GREATEST(tenant_state.restore_cutoff, EXCLUDED.restore_cutoff),
    updated_at = now()
WHERE tenant_state.deleted_at IS NULL
RETURNING next_generation;

-- name: MarkTenantDeleted :exec
-- Sets the deletion marker, creating the row when absent, and clears the lease and the request (LLD §2.3 item 9).
INSERT INTO tenant_state (tenant_id, deleted_at)
VALUES (@tenant_id, now())
ON CONFLICT (tenant_id) DO UPDATE
SET deleted_at = COALESCE(tenant_state.deleted_at, now()),
    rebuild_lease_until = NULL,
    rebuild_requested_at = NULL,
    updated_at = now();
