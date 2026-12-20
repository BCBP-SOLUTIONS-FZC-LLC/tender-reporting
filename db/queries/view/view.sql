-- Every query reads one generation of one tenant. The lists are text, since a pool behind PgBouncer sends its arguments in
-- the simple protocol, which has no encoding for a list of uuid values.

-- name: TenderStanding :one
-- Whether the Tender is restricted and what standing the reader's departments and open tasks give on it (LLD §2.4 item 1):
-- one of the departments owns or contributes to a Deliverable that is not abandoned, or is in the Tender's shared
-- departments; or the reader holds an open task of the Tender. No row is an unknown Tender.
SELECT t.restricted,
       (t.shared_department_ids && (@departments::text[])::uuid[]
        OR EXISTS (
            SELECT 1 FROM rm_deliverable d
            WHERE d.tenant_id = t.tenant_id AND d.generation = t.generation AND d.tender_id = t.tender_id
              AND d.state <> 'abandoned'
              AND (d.owning_department_id = ANY ((@departments::text[])::uuid[])
                   OR d.contributing_department_ids && (@departments::text[])::uuid[])))::boolean AS by_department,
       EXISTS (
           SELECT 1 FROM rm_task k
           WHERE k.tenant_id = t.tenant_id AND k.generation = t.generation AND k.tender_id = t.tender_id
             AND k.ended_at IS NULL
             AND (k.assignee_user_ids @> ARRAY[@user_id::uuid] OR k.lead_user_id = @user_id::uuid))::boolean AS by_open_task
FROM rm_tender t
WHERE t.tenant_id = @tenant_id AND t.generation = @generation AND t.tender_id = @tender_id;

-- name: ProgressDeliverables :many
-- Every Deliverable of the Tender with the open task that holds it: the one due first when a Deliverable has several, a
-- task with no due date last. A Deliverable is overdue when its own due date has passed at the database's time and it is
-- neither approved nor abandoned (LLD §2.6 items 1 and 2).
SELECT d.deliverable_id, d.deliverable_key, d.owning_department_id, d.contributing_department_ids, d.state,
       d.owner_user_id, d.due_at,
       COALESCE(d.due_at < now() AND d.state NOT IN ('approved', 'abandoned'), false)::boolean AS overdue,
       (k.task_id IS NOT NULL)::boolean AS held,
       k.lead_user_id AS lead_user_id,
       COALESCE(k.assignee_user_ids, '{}')::uuid[] AS assignee_user_ids,
       k.due_at AS step_due_at
FROM rm_deliverable d
LEFT JOIN LATERAL (
    SELECT t.task_id, t.lead_user_id, t.assignee_user_ids, t.due_at
    FROM rm_task t
    WHERE t.tenant_id = d.tenant_id AND t.generation = d.generation AND t.tender_id = d.tender_id
      AND t.deliverable_id = d.deliverable_id AND t.ended_at IS NULL
    ORDER BY t.due_at NULLS LAST, t.task_id
    LIMIT 1
) k ON true
WHERE d.tenant_id = @tenant_id AND d.generation = @generation AND d.tender_id = @tender_id
ORDER BY NULLIF(d.deliverable_key, '') NULLS LAST, d.deliverable_id;

-- name: ProgressSections :many
SELECT s.deliverable_id, s.section_id, s.section_state
FROM rm_section s
WHERE s.tenant_id = @tenant_id AND s.generation = @generation AND s.tender_id = @tender_id
ORDER BY s.deliverable_id, s.section_id;

-- name: MappedTasks :many
-- The Tender and Deliverable of each task the read model holds whose Tender it holds too (LLD §2.4 item 6, §2.6 item 3).
SELECT k.task_id, k.tender_id, k.deliverable_id, t.restricted
FROM rm_task k
JOIN rm_tender t ON t.tenant_id = k.tenant_id AND t.generation = k.generation AND t.tender_id = k.tender_id
WHERE k.tenant_id = @tenant_id AND k.generation = @generation AND k.task_id = ANY ((@task_ids::text[])::uuid[]);

-- name: DepartmentRestrictedTenders :many
-- The restricted Tenders among the department's open tasks (LLD §2.4 item 6).
SELECT DISTINCT k.tender_id::uuid AS tender_id
FROM rm_task k
JOIN rm_tender t ON t.tenant_id = k.tenant_id AND t.generation = k.generation AND t.tender_id = k.tender_id
WHERE k.tenant_id = @tenant_id AND k.generation = @generation AND k.department_id = @department_id
  AND k.ended_at IS NULL AND t.restricted;

-- name: DepartmentTasks :many
-- The department's open tasks whose Tender the read model holds, without those of a restricted Tender the reader holds no
-- grant on, by due date (none last) then task id (LLD §2.6 item 4). @granted lists the restricted Tenders the reader may
-- see; an empty list hides every restricted Tender.
SELECT k.task_id, k.tender_id, k.deliverable_id, k.node_key, k.department_id, k.due_at, k.assignee_user_ids, k.lead_user_id
FROM rm_task k
JOIN rm_tender t ON t.tenant_id = k.tenant_id AND t.generation = k.generation AND t.tender_id = k.tender_id
WHERE k.tenant_id = @tenant_id AND k.generation = @generation AND k.department_id = @department_id
  AND k.ended_at IS NULL
  AND NOT (t.restricted AND t.tender_id::text <> ALL (@granted::text[]))
ORDER BY k.due_at NULLS LAST, k.task_id
LIMIT @row_limit;
