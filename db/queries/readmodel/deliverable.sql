-- name: UpsertDeliverable :exec
-- A newer or equal sequence replaces the row. An older one fills only the empty columns of a row an abandonment created
-- before the Deliverable's own event (record_version is null then), and changes nothing else (LLD §2.2 items 6 and 7).
INSERT INTO rm_deliverable (tenant_id, generation, deliverable_id, tender_id, stage_id, package_id, deliverable_key,
                            owning_department_id, contributing_department_ids, state, prepare_node_key, review_node_key,
                            approve_node_key, owner_user_id, due_at, record_version, occurred_at, seq)
VALUES (@tenant_id, @generation, @deliverable_id, @tender_id, @stage_id, @package_id, @deliverable_key,
        @owning_department_id, (@contributing_department_ids::text[])::uuid[], @state, @prepare_node_key, @review_node_key,
        @approve_node_key, @owner_user_id, @due_at, @record_version, @occurred_at, @seq)
ON CONFLICT (tenant_id, generation, deliverable_id) DO UPDATE
SET tender_id = EXCLUDED.tender_id,
    stage_id = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.stage_id ELSE COALESCE(rm_deliverable.stage_id, EXCLUDED.stage_id) END,
    package_id = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.package_id WHEN rm_deliverable.record_version IS NULL THEN COALESCE(rm_deliverable.package_id, EXCLUDED.package_id) ELSE rm_deliverable.package_id END,
    deliverable_key = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.deliverable_key WHEN rm_deliverable.record_version IS NULL THEN COALESCE(rm_deliverable.deliverable_key, EXCLUDED.deliverable_key) ELSE rm_deliverable.deliverable_key END,
    owning_department_id = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.owning_department_id ELSE COALESCE(rm_deliverable.owning_department_id, EXCLUDED.owning_department_id) END,
    contributing_department_ids = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.contributing_department_ids WHEN rm_deliverable.record_version IS NULL AND cardinality(rm_deliverable.contributing_department_ids) = 0 THEN EXCLUDED.contributing_department_ids ELSE rm_deliverable.contributing_department_ids END,
    prepare_node_key = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.prepare_node_key WHEN rm_deliverable.record_version IS NULL THEN COALESCE(rm_deliverable.prepare_node_key, EXCLUDED.prepare_node_key) ELSE rm_deliverable.prepare_node_key END,
    review_node_key = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.review_node_key WHEN rm_deliverable.record_version IS NULL THEN COALESCE(rm_deliverable.review_node_key, EXCLUDED.review_node_key) ELSE rm_deliverable.review_node_key END,
    approve_node_key = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.approve_node_key WHEN rm_deliverable.record_version IS NULL THEN COALESCE(rm_deliverable.approve_node_key, EXCLUDED.approve_node_key) ELSE rm_deliverable.approve_node_key END,
    owner_user_id = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.owner_user_id WHEN rm_deliverable.record_version IS NULL THEN COALESCE(rm_deliverable.owner_user_id, EXCLUDED.owner_user_id) ELSE rm_deliverable.owner_user_id END,
    due_at = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.due_at WHEN rm_deliverable.record_version IS NULL THEN COALESCE(rm_deliverable.due_at, EXCLUDED.due_at) ELSE rm_deliverable.due_at END,
    record_version = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.record_version ELSE rm_deliverable.record_version END,
    state = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.state ELSE rm_deliverable.state END,
    occurred_at = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.occurred_at ELSE rm_deliverable.occurred_at END,
    seq = GREATEST(EXCLUDED.seq, rm_deliverable.seq);

-- name: UpsertDeliverableAbandoned :exec
-- Sets the state to abandoned under the sequence, and creates the row from the Stage and the owning department the
-- event carries when it arrives first (LLD §2.2 item 7).
INSERT INTO rm_deliverable (tenant_id, generation, deliverable_id, tender_id, stage_id, owning_department_id, state, occurred_at, seq)
VALUES (@tenant_id, @generation, @deliverable_id, @tender_id, @stage_id, @owning_department_id, 'abandoned', @occurred_at, @seq)
ON CONFLICT (tenant_id, generation, deliverable_id) DO UPDATE
SET stage_id = COALESCE(rm_deliverable.stage_id, EXCLUDED.stage_id),
    owning_department_id = COALESCE(rm_deliverable.owning_department_id, EXCLUDED.owning_department_id),
    state = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN 'abandoned' ELSE rm_deliverable.state END,
    occurred_at = CASE WHEN EXCLUDED.seq >= rm_deliverable.seq THEN EXCLUDED.occurred_at ELSE rm_deliverable.occurred_at END,
    seq = GREATEST(EXCLUDED.seq, rm_deliverable.seq);

-- name: MapOpenTasksToDeliverable :exec
-- A task whose Deliverable was not yet known is mapped when the Deliverable's row arrives, by Tender, Stage and node key
-- (LLD §2.2 item 9).
UPDATE rm_task t
SET deliverable_id = d.deliverable_id
FROM rm_deliverable d
WHERE t.tenant_id = @tenant_id AND t.generation = @generation AND t.deliverable_id IS NULL
  AND d.tenant_id = t.tenant_id AND d.generation = t.generation AND d.deliverable_id = @deliverable_id
  AND d.tender_id = t.tender_id AND d.stage_id = t.stage_id
  AND t.node_key IN (d.prepare_node_key, d.review_node_key, d.approve_node_key);

-- name: UpsertSection :exec
INSERT INTO rm_section (tenant_id, generation, section_id, tender_id, deliverable_id, section_state, occurred_at, seq)
VALUES (@tenant_id, @generation, @section_id, @tender_id, @deliverable_id, @section_state, @occurred_at, @seq)
ON CONFLICT (tenant_id, generation, section_id) DO UPDATE
SET tender_id = EXCLUDED.tender_id, deliverable_id = EXCLUDED.deliverable_id, section_state = EXCLUDED.section_state,
    occurred_at = EXCLUDED.occurred_at, seq = EXCLUDED.seq
WHERE EXCLUDED.seq >= rm_section.seq;

-- name: UpsertRecord :exec
INSERT INTO rm_record (tenant_id, generation, record_id, record_type, tender_id, deliverable_id, kind, state, occurred_at, seq)
VALUES (@tenant_id, @generation, @record_id, @record_type, @tender_id, @deliverable_id, @kind, @state, @occurred_at, @seq)
ON CONFLICT (tenant_id, generation, record_id) DO UPDATE
SET record_type = EXCLUDED.record_type, tender_id = EXCLUDED.tender_id, deliverable_id = EXCLUDED.deliverable_id,
    kind = EXCLUDED.kind, state = EXCLUDED.state, occurred_at = EXCLUDED.occurred_at, seq = EXCLUDED.seq
WHERE EXCLUDED.seq >= rm_record.seq;

-- name: UpsertOutcome :exec
-- One row, one sequence. A row made after TenderRestricted took the Tender row's flag (LLD §2.2 items 5, 6 and 11).
INSERT INTO rm_outcome (tenant_id, generation, outcome_id, tender_id, final_state, client_id, sector, region, currency,
                        reason_category, estimated_value, awarded_value, bid_cost_hours, bid_cost_amount,
                        bid_cost_currency, bid_cost_by_category, withdrawn_by, submitted_at, closed_on, competitors,
                        restricted, record_version, seq)
VALUES (@tenant_id, @generation, @outcome_id, @tender_id, @final_state, @client_id, @sector, @region, @currency,
        @reason_category, sqlc.narg(estimated_value)::text::numeric, sqlc.narg(awarded_value)::text::numeric,
        sqlc.narg(bid_cost_hours)::text::numeric, sqlc.narg(bid_cost_amount)::text::numeric, @bid_cost_currency,
        @bid_cost_by_category::jsonb, @withdrawn_by, @submitted_at, @closed_on, @competitors::jsonb,
        @restricted::boolean OR COALESCE((SELECT t.restricted FROM rm_tender t
                                          WHERE t.tenant_id = @tenant_id AND t.generation = @generation AND t.tender_id = @tender_id), false),
        @record_version, @seq)
ON CONFLICT (tenant_id, generation, outcome_id) DO UPDATE
SET tender_id = EXCLUDED.tender_id, final_state = EXCLUDED.final_state, client_id = EXCLUDED.client_id,
    sector = EXCLUDED.sector, region = EXCLUDED.region, currency = EXCLUDED.currency,
    reason_category = EXCLUDED.reason_category, estimated_value = EXCLUDED.estimated_value,
    awarded_value = EXCLUDED.awarded_value, bid_cost_hours = EXCLUDED.bid_cost_hours,
    bid_cost_amount = EXCLUDED.bid_cost_amount, bid_cost_currency = EXCLUDED.bid_cost_currency,
    bid_cost_by_category = EXCLUDED.bid_cost_by_category, withdrawn_by = EXCLUDED.withdrawn_by,
    submitted_at = EXCLUDED.submitted_at, closed_on = EXCLUDED.closed_on, competitors = EXCLUDED.competitors,
    restricted = rm_outcome.restricted OR EXCLUDED.restricted, record_version = EXCLUDED.record_version,
    seq = EXCLUDED.seq
WHERE EXCLUDED.seq >= rm_outcome.seq;

-- name: UpsertExchangeRates :exec
-- Replaces the tenant's row when the settings version is at or above the stored one (LLD §2.2 item 10).
INSERT INTO rm_exchange_rates (tenant_id, generation, base_currency, rates, settings_version)
VALUES (@tenant_id, @generation, @base_currency, @rates::jsonb, @settings_version)
ON CONFLICT (tenant_id, generation) DO UPDATE
SET base_currency = EXCLUDED.base_currency, rates = EXCLUDED.rates, settings_version = EXCLUDED.settings_version,
    updated_at = now()
WHERE EXCLUDED.settings_version >= rm_exchange_rates.settings_version;
