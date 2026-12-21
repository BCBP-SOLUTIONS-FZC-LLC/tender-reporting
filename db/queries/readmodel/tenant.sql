-- name: InsertTenantForFirstEvent :exec
-- The first event of an unknown tenant inserts its row at generation 1 and requests the seed rebuild; two first events
-- insert one row (LLD §2.3 item 8).
INSERT INTO tenant_state (tenant_id, rebuild_requested_at)
VALUES (@tenant_id, now())
ON CONFLICT (tenant_id) DO NOTHING;

-- name: LockTenantState :one
-- Every event transaction holds the row under a key-share lock, which the flip's exclusive lock waits for (LLD §2.3
-- item 3). A key-share lock does not conflict with the update of last_applied_at, so two event transactions of one
-- tenant never deadlock on the row.
SELECT current_generation, rebuilding_generation, restore_cutoff, deleted_at
FROM tenant_state
WHERE tenant_id = @tenant_id
FOR KEY SHARE;

-- name: RaiseLastAppliedAt :exec
-- The envelope time of the newest event applied (LLD §3.1).
UPDATE tenant_state
SET last_applied_at = GREATEST(COALESCE(last_applied_at, @applied_at::timestamptz), @applied_at::timestamptz),
    updated_at = now()
WHERE tenant_id = @tenant_id;
