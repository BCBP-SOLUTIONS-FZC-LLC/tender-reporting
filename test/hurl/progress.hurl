# GET /api/v1/tenders/{tender_id}/progress (LLD §4.5). {{seeded_tenant}} holds Tender {{seeded_tender}} with one overdue Deliverable
# owned by Contracts, a Section and an open task held by {{seeded_holder}} (scripts/blackbox-seed.sql); its restricted Tender
# {{restricted_tender}} has one too, and the Tender ACL stub grants nobody a view on it.

# A Tender Admin reads the Deliverables with the holder, the step due date, the overdue flag and the Sections.
GET {{base_url}}/api/v1/tenders/{{seeded_tender}}/progress
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.tender_id" == "{{seeded_tender}}"
jsonpath "$.as_of" == "2026-12-01T10:00:00Z"
jsonpath "$.deliverables" count == 1
jsonpath "$.deliverables[0].deliverable_id" == "{{seeded_deliverable}}"
jsonpath "$.deliverables[0].deliverable_key" == "scope"
jsonpath "$.deliverables[0].owning_department_id" == "{{contracts_department}}"
jsonpath "$.deliverables[0].state" == "in_progress"
jsonpath "$.deliverables[0].due_at" == "2001-01-01T09:00:00Z"
jsonpath "$.deliverables[0].overdue" == true
jsonpath "$.deliverables[0].holder.lead_user_id" == "{{seeded_holder}}"
jsonpath "$.deliverables[0].step_due_at" == "2100-01-01T09:00:00Z"
jsonpath "$.deliverables[0].sections" count == 1
jsonpath "$.deliverables[0].sections[0].section_state" == "drafted"

# The owning department reads it, as does a Tender/BD member (through the Catalog).
GET {{base_url}}/api/v1/tenders/{{seeded_tender}}/progress
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
x-departments: {{contracts_department}}:preparator
HTTP 200

GET {{base_url}}/api/v1/tenders/{{seeded_tender}}/progress
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
x-departments: {{tender_bd_department}}:reviewer
HTTP 200

# A reader with no standing on the Tender, an unknown Tender and a restricted Tender with no grant are all not found.
GET {{base_url}}/api/v1/tenders/{{seeded_tender}}/progress
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
x-departments: {{other_department}}:approver
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "TENDER_NOT_FOUND"

GET {{base_url}}/api/v1/tenders/{{report_tenant}}/progress
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "TENDER_NOT_FOUND"

GET {{base_url}}/api/v1/tenders/{{restricted_tender}}/progress
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "TENDER_NOT_FOUND"

# A tenant whose read model is not seeded asks the caller to retry; a deleted tenant is not found.
GET {{base_url}}/api/v1/tenders/{{seeded_tender}}/progress
x-tenant-id: {{report_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 503
[Asserts]
header "Retry-After" == "30"
jsonpath "$.errorCode" == "READ_MODEL_SEEDING"

# Refusals of the request: a Tender id that is no UUID, and a parameter the route does not take.
GET {{base_url}}/api/v1/tenders/not-a-uuid/progress
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/tenders/{{seeded_tender}}/progress?limit=5
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# No identity.
GET {{base_url}}/api/v1/tenders/{{seeded_tender}}/progress
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"
