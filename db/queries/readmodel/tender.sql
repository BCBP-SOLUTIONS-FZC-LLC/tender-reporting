-- name: UpsertTenderState :exec
-- The state group, applied when its chain_seq is at or above the stored one (LLD §2.2 items 1 and 2).
INSERT INTO rm_tender (tenant_id, generation, tender_id, state, held_from_state, state_changed_at, terminal_at, state_seq)
VALUES (@tenant_id, @generation, @tender_id, @state, @held_from_state, @state_changed_at, @terminal_at, @seq)
ON CONFLICT (tenant_id, generation, tender_id) DO UPDATE
SET state = EXCLUDED.state, held_from_state = EXCLUDED.held_from_state, state_changed_at = EXCLUDED.state_changed_at,
    terminal_at = EXCLUDED.terminal_at, state_seq = EXCLUDED.state_seq, updated_at = now()
WHERE EXCLUDED.state_seq >= rm_tender.state_seq;

-- name: UpsertTenderDetails :exec
-- The details group, replaced whole when its chain_seq is at or above the stored one (LLD §2.2 item 2).
INSERT INTO rm_tender (tenant_id, generation, tender_id, client_id, bd_owner_user_id, sector, region, estimated_value,
                       estimated_value_currency, submission_deadline, details_seq)
VALUES (@tenant_id, @generation, @tender_id, @client_id, @bd_owner_user_id, @sector, @region,
        sqlc.narg(estimated_value)::text::numeric, @estimated_value_currency, @submission_deadline, @seq)
ON CONFLICT (tenant_id, generation, tender_id) DO UPDATE
SET client_id = EXCLUDED.client_id, bd_owner_user_id = EXCLUDED.bd_owner_user_id, sector = EXCLUDED.sector,
    region = EXCLUDED.region, estimated_value = EXCLUDED.estimated_value,
    estimated_value_currency = EXCLUDED.estimated_value_currency, submission_deadline = EXCLUDED.submission_deadline,
    details_seq = EXCLUDED.details_seq, updated_at = now()
WHERE EXCLUDED.details_seq >= rm_tender.details_seq;

-- name: UpsertTenderDepartments :exec
-- The departments group (LLD §2.2 items 2 and 4).
INSERT INTO rm_tender (tenant_id, generation, tender_id, shared_department_ids, departments_version, departments_seq)
VALUES (@tenant_id, @generation, @tender_id, (@shared_department_ids::text[])::uuid[], @version, @seq)
ON CONFLICT (tenant_id, generation, tender_id) DO UPDATE
SET shared_department_ids = EXCLUDED.shared_department_ids, departments_version = EXCLUDED.departments_version,
    departments_seq = EXCLUDED.departments_seq, updated_at = now()
WHERE EXCLUDED.departments_seq >= rm_tender.departments_seq;

-- name: SetTenderReceivedAt :exec
-- received_at is set once, outside every sequence guard (LLD §2.2 item 3).
INSERT INTO rm_tender (tenant_id, generation, tender_id, received_at)
VALUES (@tenant_id, @generation, @tender_id, @received_at)
ON CONFLICT (tenant_id, generation, tender_id) DO UPDATE
SET received_at = COALESCE(rm_tender.received_at, EXCLUDED.received_at), updated_at = now();

-- name: LockTenderRestriction :exec
-- Held to the end of the transaction by both commands that write the restricted flag of an outcome row, so neither
-- misses the row the other has not yet committed (LLD §2.2 item 5).
SELECT pg_advisory_xact_lock(hashtextextended(@lock_key::text, 0));

-- name: SetTenderRestricted :exec
-- The restricted flag is only ever set (LLD §2.2 item 5).
INSERT INTO rm_tender (tenant_id, generation, tender_id, restricted)
VALUES (@tenant_id, @generation, @tender_id, true)
ON CONFLICT (tenant_id, generation, tender_id) DO UPDATE
SET restricted = true, updated_at = now();

-- name: SetOutcomeRestricted :exec
UPDATE rm_outcome
SET restricted = true
WHERE tenant_id = @tenant_id AND generation = @generation AND tender_id = @tender_id;
