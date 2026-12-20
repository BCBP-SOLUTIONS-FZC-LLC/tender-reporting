-- Every query reads one generation of one tenant and leaves out each restricted row whose Tender the reader holds no grant
-- on: @granted lists the restricted Tenders the reader may see (LLD §2.4 item 5). An empty list hides every restricted
-- Tender. The list is text, since a pool behind PgBouncer sends its arguments in the simple protocol, which has no
-- encoding for a list of uuid values. A date range is inclusive at both ends, in UTC (LLD §2.5).

-- name: SetAnalyticsTimeout :exec
-- An analytics query holds the analytics statement timeout (15 seconds by default), where the pool's default is 5
-- (LLD §7.3, §8.1). The setting lasts for the transaction.
SELECT set_config('statement_timeout', @millis::text, true);

-- name: RestrictedTenders :many
-- The restricted Tenders of the rows a report reads (LLD §2.4 item 3).
SELECT t.tender_id::uuid AS tender_id
FROM rm_tender t
WHERE t.tenant_id = @tenant_id AND t.generation = @generation AND t.restricted AND @with_tenders::boolean
UNION
SELECT o.tender_id::uuid
FROM rm_outcome o
WHERE o.tenant_id = @tenant_id AND o.generation = @generation AND o.restricted AND @with_outcomes::boolean;

-- name: PipelineCells :many
-- Tenders by state and currency of estimated value, the current state with no period (LLD §2.5, pipeline).
SELECT t.state::text AS state, t.estimated_value_currency AS currency,
       count(*)::bigint AS tenders, count(t.estimated_value)::bigint AS valued,
       COALESCE(sum(t.estimated_value), 0)::text AS total
FROM rm_tender t
WHERE t.tenant_id = @tenant_id AND t.generation = @generation
  AND t.state IN ('received', 'assessing', 'active', 'submitted', 'won', 'on_hold')
  AND NOT (t.restricted AND t.tender_id::text <> ALL (@granted::text[]))
GROUP BY t.state, t.estimated_value_currency;

-- name: PipelineHeldFrom :many
-- The On hold Tenders by the state each was held from (LLD §2.5, A8).
SELECT t.held_from_state::text AS state, count(*)::bigint AS tenders
FROM rm_tender t
WHERE t.tenant_id = @tenant_id AND t.generation = @generation
  AND t.state = 'on_hold' AND t.held_from_state IS NOT NULL
  AND NOT (t.restricted AND t.tender_id::text <> ALL (@granted::text[]))
GROUP BY t.held_from_state;

-- name: HitRateRows :many
-- The outcome rows submitted in the period, and the Tenders in Active, Submitted or On hold with no outcome row whose first
-- main-offer submission falls in it, counted by what became of them (LLD §2.5, hit-rate, R28). A withdrawal by the
-- company, or one with no withdrawer, is lost.
WITH submitted AS (
    SELECT o.client_id, o.sector, o.region, o.final_state::text AS final_state, o.withdrawn_by, false AS awaiting
    FROM rm_outcome o
    WHERE o.tenant_id = @tenant_id AND o.generation = @generation
      AND o.submitted_at >= (@from_date::date)::timestamp AT TIME ZONE 'UTC'
      AND o.submitted_at < ((@to_date::date) + 1)::timestamp AT TIME ZONE 'UTC'
      AND NOT (o.restricted AND o.tender_id::text <> ALL (@granted::text[]))
    UNION ALL
    SELECT t.client_id, t.sector, t.region, NULL::text, NULL::text, true
    FROM rm_tender t
    CROSS JOIN LATERAL (
        SELECT min(r.occurred_at) AS first_sent
        FROM rm_record r
        WHERE r.tenant_id = t.tenant_id AND r.generation = t.generation AND r.tender_id = t.tender_id
          AND r.record_type = 'submission' AND r.kind = 'main_offer'
    ) f
    WHERE t.tenant_id = @tenant_id AND t.generation = @generation
      AND t.state IN ('active', 'submitted', 'on_hold')
      AND NOT EXISTS (
          SELECT 1 FROM rm_outcome o
          WHERE o.tenant_id = t.tenant_id AND o.generation = t.generation AND o.tender_id = t.tender_id)
      AND f.first_sent >= (@from_date::date)::timestamp AT TIME ZONE 'UTC'
      AND f.first_sent < ((@to_date::date) + 1)::timestamp AT TIME ZONE 'UTC'
      AND NOT (t.restricted AND t.tender_id::text <> ALL (@granted::text[]))
)
SELECT jsonb_build_object('client_id', CASE WHEN @by::text = 'client' THEN s.client_id END,
                          'sector', CASE WHEN @by::text = 'sector' THEN s.sector END,
                          'region', CASE WHEN @by::text = 'region' THEN s.region END)::jsonb AS group_key,
       count(*)::bigint AS submitted,
       (count(*) FILTER (WHERE s.final_state IN ('won', 'contracted')))::bigint AS won,
       (count(*) FILTER (WHERE s.final_state = 'lost'
                            OR (s.final_state = 'withdrawn' AND s.withdrawn_by IS DISTINCT FROM 'counterparty')))::bigint AS lost,
       (count(*) FILTER (WHERE s.final_state = 'withdrawn' AND s.withdrawn_by = 'counterparty'))::bigint AS withdrawn_by_counterparty,
       (count(*) FILTER (WHERE s.final_state = 'lapsed'))::bigint AS lapsed,
       (count(*) FILTER (WHERE s.awaiting))::bigint AS awaiting
FROM submitted s
GROUP BY 1;

-- name: AwardedValueCells :many
-- The won and contracted outcomes closed in the period, by group and currency of awarded value (LLD §2.5, awarded-value).
SELECT jsonb_build_object('client_id', CASE WHEN @by::text = 'client' THEN o.client_id END,
                          'sector', CASE WHEN @by::text = 'sector' THEN o.sector END,
                          'region', CASE WHEN @by::text = 'region' THEN o.region END)::jsonb AS group_key,
       o.currency AS currency,
       count(*)::bigint AS tenders, count(o.awarded_value)::bigint AS valued,
       COALESCE(sum(o.awarded_value), 0)::text AS total
FROM rm_outcome o
WHERE o.tenant_id = @tenant_id AND o.generation = @generation
  AND o.final_state IN ('won', 'contracted')
  AND o.closed_on BETWEEN @from_date::date AND @to_date::date
  AND NOT (o.restricted AND o.tender_id::text <> ALL (@granted::text[]))
GROUP BY 1, 2;

-- name: BidCostCells :many
-- The outcomes with a bid cost closed in the period, by group and currency (LLD §2.5, bid-cost).
SELECT jsonb_build_object('client_id', CASE WHEN @by::text = 'client' THEN o.client_id END,
                          'sector', CASE WHEN @by::text = 'sector' THEN o.sector END,
                          'region', CASE WHEN @by::text = 'region' THEN o.region END)::jsonb AS group_key,
       o.bid_cost_currency AS currency,
       count(*)::bigint AS tenders,
       count(o.bid_cost_hours)::bigint AS hours_count, count(o.bid_cost_amount)::bigint AS amount_count,
       COALESCE(sum(o.bid_cost_hours), 0)::text AS hours, COALESCE(sum(o.bid_cost_amount), 0)::text AS amount
FROM rm_outcome o
WHERE o.tenant_id = @tenant_id AND o.generation = @generation
  AND (o.bid_cost_amount IS NOT NULL OR o.bid_cost_hours IS NOT NULL)
  AND o.closed_on BETWEEN @from_date::date AND @to_date::date
  AND NOT (o.restricted AND o.tender_id::text <> ALL (@granted::text[]))
GROUP BY 1, 2;

-- name: BidCostCategoryCells :many
-- Each category's amount in each currency over the same outcomes, with the Tenders that name the category (LLD §2.5,
-- A12).
SELECT jsonb_build_object('client_id', CASE WHEN @by::text = 'client' THEN o.client_id END,
                          'sector', CASE WHEN @by::text = 'sector' THEN o.sector END,
                          'region', CASE WHEN @by::text = 'region' THEN o.region END)::jsonb AS group_key,
       o.bid_cost_currency::text AS currency, kv.key::text AS category,
       count(*)::bigint AS tenders, COALESCE(sum(kv.value::numeric), 0)::text AS total
FROM rm_outcome o
CROSS JOIN LATERAL jsonb_each_text(o.bid_cost_by_category) AS kv
WHERE o.tenant_id = @tenant_id AND o.generation = @generation
  AND (o.bid_cost_amount IS NOT NULL OR o.bid_cost_hours IS NOT NULL)
  AND o.bid_cost_currency IS NOT NULL
  AND o.closed_on BETWEEN @from_date::date AND @to_date::date
  AND NOT (o.restricted AND o.tender_id::text <> ALL (@granted::text[]))
GROUP BY 1, 2, 3;

-- name: OutcomeReasonRows :many
-- The lost and declined outcomes closed in the period, by final state and reason category (LLD §2.5, outcome-reasons).
SELECT o.final_state::text AS final_state, o.reason_category AS reason, count(*)::bigint AS tenders
FROM rm_outcome o
WHERE o.tenant_id = @tenant_id AND o.generation = @generation
  AND o.final_state IN ('lost', 'declined')
  AND o.closed_on BETWEEN @from_date::date AND @to_date::date
  AND NOT (o.restricted AND o.tender_id::text <> ALL (@granted::text[]))
GROUP BY o.final_state, o.reason_category;

-- name: CompetitorRows :many
-- Each competitor named on an outcome closed in the period; a price with no currency takes the outcome's (LLD §2.5,
-- competitors).
SELECT o.outcome_id, o.closed_on, o.currency AS outcome_currency, c.elem::jsonb AS competitor
FROM rm_outcome o
CROSS JOIN LATERAL jsonb_array_elements(o.competitors) AS c(elem)
WHERE o.tenant_id = @tenant_id AND o.generation = @generation
  AND jsonb_typeof(o.competitors) = 'array'
  AND o.closed_on BETWEEN @from_date::date AND @to_date::date
  AND NOT (o.restricted AND o.tender_id::text <> ALL (@granted::text[]));

-- name: ExchangeRates :one
-- The tenant's base currency and rate list in the generation (LLD §3.8); no row means no base currency.
SELECT base_currency, rates
FROM rm_exchange_rates
WHERE tenant_id = @tenant_id AND generation = @generation;
