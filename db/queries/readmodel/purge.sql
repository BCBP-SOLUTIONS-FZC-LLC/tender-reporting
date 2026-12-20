-- name: PurgeTenders :execrows
-- Deletes up to batch rows of the tenant from rm_tender: every row when everything is set, else the rows of a generation
-- that is neither current nor rebuilding (LLD §2.3 items 4.4 and 9).
DELETE FROM rm_tender t
WHERE t.tenant_id = @tenant_id AND (t.generation, t.tender_id) IN (
  SELECT i.generation, i.tender_id FROM rm_tender i
  WHERE i.tenant_id = @tenant_id AND (@everything::bool OR (
    i.generation <> (SELECT s.current_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)
    AND i.generation IS DISTINCT FROM (SELECT s.rebuilding_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)))
  LIMIT @batch::int);

-- name: PurgeDeliverables :execrows
DELETE FROM rm_deliverable t
WHERE t.tenant_id = @tenant_id AND (t.generation, t.deliverable_id) IN (
  SELECT i.generation, i.deliverable_id FROM rm_deliverable i
  WHERE i.tenant_id = @tenant_id AND (@everything::bool OR (
    i.generation <> (SELECT s.current_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)
    AND i.generation IS DISTINCT FROM (SELECT s.rebuilding_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)))
  LIMIT @batch::int);

-- name: PurgeSections :execrows
DELETE FROM rm_section t
WHERE t.tenant_id = @tenant_id AND (t.generation, t.section_id) IN (
  SELECT i.generation, i.section_id FROM rm_section i
  WHERE i.tenant_id = @tenant_id AND (@everything::bool OR (
    i.generation <> (SELECT s.current_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)
    AND i.generation IS DISTINCT FROM (SELECT s.rebuilding_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)))
  LIMIT @batch::int);

-- name: PurgeRecords :execrows
DELETE FROM rm_record t
WHERE t.tenant_id = @tenant_id AND (t.generation, t.record_id) IN (
  SELECT i.generation, i.record_id FROM rm_record i
  WHERE i.tenant_id = @tenant_id AND (@everything::bool OR (
    i.generation <> (SELECT s.current_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)
    AND i.generation IS DISTINCT FROM (SELECT s.rebuilding_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)))
  LIMIT @batch::int);

-- name: PurgeOutcomes :execrows
DELETE FROM rm_outcome t
WHERE t.tenant_id = @tenant_id AND (t.generation, t.outcome_id) IN (
  SELECT i.generation, i.outcome_id FROM rm_outcome i
  WHERE i.tenant_id = @tenant_id AND (@everything::bool OR (
    i.generation <> (SELECT s.current_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)
    AND i.generation IS DISTINCT FROM (SELECT s.rebuilding_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)))
  LIMIT @batch::int);

-- name: PurgeTasks :execrows
DELETE FROM rm_task t
WHERE t.tenant_id = @tenant_id AND (t.generation, t.task_id) IN (
  SELECT i.generation, i.task_id FROM rm_task i
  WHERE i.tenant_id = @tenant_id AND (@everything::bool OR (
    i.generation <> (SELECT s.current_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)
    AND i.generation IS DISTINCT FROM (SELECT s.rebuilding_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)))
  LIMIT @batch::int);

-- name: PurgeExchangeRates :execrows
DELETE FROM rm_exchange_rates t
WHERE t.tenant_id = @tenant_id AND t.generation IN (
  SELECT i.generation FROM rm_exchange_rates i
  WHERE i.tenant_id = @tenant_id AND (@everything::bool OR (
    i.generation <> (SELECT s.current_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)
    AND i.generation IS DISTINCT FROM (SELECT s.rebuilding_generation FROM tenant_state s WHERE s.tenant_id = @tenant_id)))
  LIMIT @batch::int);
