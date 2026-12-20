-- name: GetTenantState :one
-- The tenant's generations, rebuild lease and deletion marker (LLD §3.1), as the rebuild status route reads them.
SELECT tenant_id, current_generation, rebuilding_generation, next_generation, rebuild_requested_at,
       rebuild_lease_until, restore_cutoff, seeded_at, last_applied_at, deleted_at
FROM tenant_state
WHERE tenant_id = $1;
