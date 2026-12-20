# GET /api/v1/workload (LLD §4.6). A reader's own list comes from the Workflow Engine stub, which lists task {{seeded_task}} (a task of the
# seeded read model) and one task the read model does not hold; a department's list comes from the read model, whose restricted
# Tender's task the Tender ACL stub leaves out (scripts/blackbox-seed.sql).

# The reader's own tasks: the task the read model maps to a Tender, and none of the engine's other.
GET {{base_url}}/api/v1/workload
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
HTTP 200
[Asserts]
jsonpath "$.as_of" == "2026-12-01T10:00:00Z"
jsonpath "$.items" count == 1
jsonpath "$.items[0].task_id" == "{{seeded_task}}"
jsonpath "$.items[0].tender_id" == "{{seeded_tender}}"
jsonpath "$.items[0].deliverable_id" == "{{seeded_deliverable}}"
jsonpath "$.items[0].status" == "READY"
jsonpath "$.items[0].due_at" == "2100-01-01T09:00:00Z"
jsonpath "$.next_cursor" == null
jsonpath "$.truncated" == false

# A department's tasks, read by one of its approvers, the Tender Admin and the Tenant Admin; the restricted Tender's task is left out.
GET {{base_url}}/api/v1/workload?department_id={{contracts_department}}
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
x-departments: {{contracts_department}}:approver
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].task_id" == "{{seeded_task}}"
jsonpath "$.items[0].lead_user_id" == "{{seeded_holder}}"
jsonpath "$.items[0].assignee_user_ids[0]" == "{{seeded_holder}}"
jsonpath "$.items[0].status" == null

GET {{base_url}}/api/v1/workload?department_id={{contracts_department}}&limit=1
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.items" count == 1

GET {{base_url}}/api/v1/workload?department_id={{contracts_department}}
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
HTTP 200

# A department's list is refused to any other reader.
GET {{base_url}}/api/v1/workload?department_id={{contracts_department}}
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
x-departments: {{contracts_department}}:reviewer
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

GET {{base_url}}/api/v1/workload?department_id={{contracts_department}}
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
x-departments: {{other_department}}:approver
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

# A tenant whose read model is not seeded asks the caller to retry.
GET {{base_url}}/api/v1/workload
x-tenant-id: {{report_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
HTTP 503
[Asserts]
header "Retry-After" == "30"
jsonpath "$.errorCode" == "READ_MODEL_SEEDING"

# Refusals of the request: a limit out of range, an unknown, repeated or empty parameter, a department that is no UUID and a cursor that is not ours.
GET {{base_url}}/api/v1/workload?limit=0
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/workload?limit=101
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/workload?colour=red
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/workload?limit=5&limit=6
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/workload?department_id=not-a-uuid
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/workload?cursor=!!
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "INVALID_CURSOR"

# No identity.
GET {{base_url}}/api/v1/workload
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"
