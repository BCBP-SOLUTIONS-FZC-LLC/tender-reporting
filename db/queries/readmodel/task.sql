-- name: CreateTask :exec
-- Creates the row or fills only its empty columns; an ended task never changes again (LLD §2.2 item 8).
INSERT INTO rm_task (tenant_id, generation, task_id, tender_id, stage_id, node_key, department_id, assignee_user_ids, due_at)
VALUES (@tenant_id, @generation, @task_id, @tender_id, @stage_id, @node_key, @department_id, (@assignee_user_ids::text[])::uuid[], @due_at)
ON CONFLICT (tenant_id, generation, task_id) DO UPDATE
SET assignee_user_ids = CASE WHEN cardinality(rm_task.assignee_user_ids) = 0 THEN EXCLUDED.assignee_user_ids ELSE rm_task.assignee_user_ids END,
    due_at = COALESCE(rm_task.due_at, EXCLUDED.due_at)
WHERE rm_task.ended_at IS NULL;

-- name: ClaimTask :exec
-- Sets the lead; the last claim to arrive stands (LLD §2.2 item 8).
INSERT INTO rm_task (tenant_id, generation, task_id, tender_id, stage_id, node_key, department_id, assignee_user_ids, lead_user_id)
VALUES (@tenant_id, @generation, @task_id, @tender_id, @stage_id, @node_key, @department_id, (@assignee_user_ids::text[])::uuid[], @lead_user_id)
ON CONFLICT (tenant_id, generation, task_id) DO UPDATE
SET lead_user_id = EXCLUDED.lead_user_id
WHERE rm_task.ended_at IS NULL;

-- name: ReassignTask :exec
-- Replaces the old holder with the new one, and moves the lead with the assignment when the old holder led (LLD §2.2 item 8).
INSERT INTO rm_task (tenant_id, generation, task_id, tender_id, stage_id, node_key, department_id, assignee_user_ids)
VALUES (@tenant_id, @generation, @task_id, @tender_id, @stage_id, @node_key, @department_id, (@assignee_user_ids::text[])::uuid[])
ON CONFLICT (tenant_id, generation, task_id) DO UPDATE
SET assignee_user_ids = array_append(array_remove(array_remove(rm_task.assignee_user_ids, sqlc.narg(old_user_id)::uuid), @new_user_id::uuid), @new_user_id::uuid),
    lead_user_id = CASE WHEN rm_task.lead_user_id = sqlc.narg(old_user_id)::uuid THEN @new_user_id::uuid ELSE rm_task.lead_user_id END
WHERE rm_task.ended_at IS NULL;

-- name: EndTask :exec
-- An end that arrives first creates the row as ended (LLD §2.2 item 8).
INSERT INTO rm_task (tenant_id, generation, task_id, tender_id, stage_id, node_key, department_id, assignee_user_ids, ended_at, end_reason)
VALUES (@tenant_id, @generation, @task_id, @tender_id, @stage_id, @node_key, @department_id, (@assignee_user_ids::text[])::uuid[], @ended_at, @end_reason)
ON CONFLICT (tenant_id, generation, task_id) DO UPDATE
SET ended_at = EXCLUDED.ended_at, end_reason = EXCLUDED.end_reason
WHERE rm_task.ended_at IS NULL;

-- name: MapTaskToDeliverable :exec
-- A task maps to the Deliverable of its Tender and Stage that names its node key (LLD §2.2 item 9).
UPDATE rm_task t
SET deliverable_id = (
  SELECT d.deliverable_id FROM rm_deliverable d
  WHERE d.tenant_id = t.tenant_id AND d.generation = t.generation AND d.tender_id = t.tender_id AND d.stage_id = t.stage_id
    AND t.node_key IN (d.prepare_node_key, d.review_node_key, d.approve_node_key)
  ORDER BY d.deliverable_id
  LIMIT 1)
WHERE t.tenant_id = @tenant_id AND t.generation = @generation AND t.task_id = @task_id AND t.deliverable_id IS NULL;

-- name: FillTaskLead :exec
-- The engine's open-task read sets the lead of a task only when it has none, so a claim or reassignment event that
-- arrived first stands (LLD §2.3 item 5).
INSERT INTO rm_task (tenant_id, generation, task_id, tender_id, stage_id, node_key, department_id, assignee_user_ids, lead_user_id)
VALUES (@tenant_id, @generation, @task_id, @tender_id, @stage_id, @node_key, @department_id, (@assignee_user_ids::text[])::uuid[], @lead_user_id)
ON CONFLICT (tenant_id, generation, task_id) DO UPDATE
SET lead_user_id = COALESCE(rm_task.lead_user_id, EXCLUDED.lead_user_id)
WHERE rm_task.ended_at IS NULL;
