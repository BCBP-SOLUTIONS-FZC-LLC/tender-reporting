-- The read model of one seeded tenant of the blackbox stack, which the report routes of test/hurl/analytics.hurl read: the
-- worker is not started there, so nothing else fills it. The ids are those of test/hurl/run.sh. Every statement is
-- idempotent, since a stack that stays up is seeded again by the next `make hurl`.
\set tenant '0198c0a2-0000-7000-8000-00000000a001'
\set restricted '0198c0a2-0000-7000-8000-00000000a002'

INSERT INTO tenant_state (tenant_id, current_generation, seeded_at, last_applied_at)
VALUES (:'tenant', 1, '2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z')
ON CONFLICT (tenant_id) DO NOTHING;

-- Three active Tenders in USD and one On hold, and a restricted Tender the ACL stub grants nobody.
INSERT INTO rm_tender (tenant_id, generation, tender_id, state, held_from_state, estimated_value, estimated_value_currency, sector)
SELECT :'tenant', 1, ('0198c0a2-0000-7000-8000-00000000b00' || n)::uuid, 'active', NULL, n * 10, 'USD', 'energy'
FROM generate_series(1, 3) AS n
ON CONFLICT DO NOTHING;
INSERT INTO rm_tender (tenant_id, generation, tender_id, state, held_from_state, estimated_value, estimated_value_currency, sector)
SELECT :'tenant', 1, ('0198c0a2-0000-7000-8000-00000000b01' || n)::uuid, 'on_hold', 'active', 5, 'USD', 'energy'
FROM generate_series(1, 3) AS n
ON CONFLICT DO NOTHING;
INSERT INTO rm_tender (tenant_id, generation, tender_id, state, estimated_value, estimated_value_currency, sector, restricted)
VALUES (:'tenant', 1, :'restricted', 'active', 5, 'USD', 'energy', true)
ON CONFLICT DO NOTHING;

-- Three won and three lost outcomes closed in March 2026, and a restricted one.
INSERT INTO rm_outcome (tenant_id, generation, outcome_id, tender_id, final_state, sector, currency, reason_category, awarded_value,
                        bid_cost_amount, bid_cost_hours, bid_cost_currency, bid_cost_by_category, submitted_at, closed_on, competitors,
                        record_version, seq)
SELECT :'tenant', 1, ('0198c0a2-0000-7000-8000-00000000c00' || n)::uuid, ('0198c0a2-0000-7000-8000-00000000d00' || n)::uuid,
       CASE WHEN n <= 3 THEN 'won' ELSE 'lost' END, 'energy', 'USD', CASE WHEN n > 3 THEN 'price' END,
       CASE WHEN n <= 3 THEN 100 END, 50, 2, 'USD', '{"travel":"50.00"}', '2026-03-01T10:00:00Z', '2026-03-02',
       '[{"name":"Acme","price":"90.00"}]', 1, n
FROM generate_series(1, 6) AS n
ON CONFLICT DO NOTHING;
INSERT INTO rm_outcome (tenant_id, generation, outcome_id, tender_id, final_state, sector, currency, awarded_value, submitted_at, closed_on,
                        restricted, record_version, seq)
VALUES (:'tenant', 1, '0198c0a2-0000-7000-8000-00000000c0f1', :'restricted', 'won', 'energy', 'USD', 7000, '2026-03-01T10:00:00Z', '2026-03-02',
        true, 1, 9)
ON CONFLICT DO NOTHING;

-- One overdue Deliverable of Tender ...b001 owned by the Contracts department, with a Section and an open task held by a
-- user (test/hurl/progress.hurl, test/hurl/workload.hurl). The engine stub lists the same task id for a reader's own list.
-- The restricted Tender has one too, which a reader without a grant never sees.
INSERT INTO rm_deliverable (tenant_id, generation, deliverable_id, tender_id, stage_id, deliverable_key, owning_department_id, state, due_at,
                            prepare_node_key, record_version, occurred_at, seq)
VALUES (:'tenant', 1, '0198c0a2-0000-7000-8000-00000000e001', '0198c0a2-0000-7000-8000-00000000b001',
        '0198c0a2-0000-7000-8000-00000000f001', 'scope', '0198c0a2-0000-7000-8000-0000000000c1', 'in_progress', '2001-01-01T09:00:00Z',
        'prepare', 1, '2026-12-01T10:00:00Z', 1),
       (:'tenant', 1, '0198c0a2-0000-7000-8000-00000000e002', :'restricted',
        '0198c0a2-0000-7000-8000-00000000f001', 'scope', '0198c0a2-0000-7000-8000-0000000000c1', 'in_progress', '2001-01-01T09:00:00Z',
        'prepare', 1, '2026-12-01T10:00:00Z', 2)
ON CONFLICT DO NOTHING;
INSERT INTO rm_section (tenant_id, generation, section_id, tender_id, deliverable_id, section_state, occurred_at, seq)
VALUES (:'tenant', 1, '0198c0a2-0000-7000-8000-00000000e101', '0198c0a2-0000-7000-8000-00000000b001',
        '0198c0a2-0000-7000-8000-00000000e001', 'drafted', '2026-12-01T10:00:00Z', 1)
ON CONFLICT DO NOTHING;
INSERT INTO rm_task (tenant_id, generation, task_id, tender_id, stage_id, node_key, department_id, assignee_user_ids, lead_user_id, due_at,
                     deliverable_id)
VALUES (:'tenant', 1, '0198c0a2-0000-7000-8000-00000000a101', '0198c0a2-0000-7000-8000-00000000b001',
        '0198c0a2-0000-7000-8000-00000000f001', 'prepare', '0198c0a2-0000-7000-8000-0000000000c1',
        ARRAY['0198c0a2-0000-7000-8000-00000000a201']::uuid[], '0198c0a2-0000-7000-8000-00000000a201', '2100-01-01T09:00:00Z',
        '0198c0a2-0000-7000-8000-00000000e001'),
       (:'tenant', 1, '0198c0a2-0000-7000-8000-00000000a102', :'restricted',
        '0198c0a2-0000-7000-8000-00000000f001', 'prepare', '0198c0a2-0000-7000-8000-0000000000c1',
        ARRAY['0198c0a2-0000-7000-8000-00000000a201']::uuid[], '0198c0a2-0000-7000-8000-00000000a201', '2100-01-01T09:00:00Z',
        '0198c0a2-0000-7000-8000-00000000e002')
ON CONFLICT DO NOTHING;

INSERT INTO rm_exchange_rates (tenant_id, generation, base_currency, rates, settings_version)
VALUES (:'tenant', 1, 'USD', '[{"currency":"EUR","rate":"1.10","as_of":"2026-12-01"}]', 1)
ON CONFLICT DO NOTHING;
