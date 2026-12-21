# The six reports of GET /api/v1/analytics/{report} (LLD §4.4). {{seeded_tenant}} holds a read model that
# scripts/blackbox-seed.sql filled (three active Tenders, three on hold, a restricted Tender nobody holds a grant on, three won and
# three lost outcomes closed in March 2026); {{report_tenant}} has none, and {{report_deleted_tenant}} is deleted here.
# The Catalog stub names the CONTRACTS department {{contracts_department}}.

# Pipeline, from the current state: the restricted Tender is left out, and the On hold Tenders carry what they were held from.
GET {{base_url}}/api/v1/analytics/pipeline
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.report" == "pipeline"
jsonpath "$.from" == null
jsonpath "$.as_of" == "2026-12-01T10:00:00Z"
jsonpath "$.groups[?(@.state=='active')].count" == 3
jsonpath "$.groups[?(@.state=='on_hold')].count" == 3
jsonpath "$.groups[?(@.state=='on_hold')].held_from[0].state" == "active"

# The base total converts at the tenant's rate; the pipeline has one currency, the base.
GET {{base_url}}/api/v1/analytics/pipeline?base_total=true
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
HTTP 200
[Asserts]
jsonpath "$.base_currency" == "USD"
jsonpath "$.groups[?(@.state=='active')].base_total.amount" == "60.00"

# Hit rate, by the whole tenant and by sector.
GET {{base_url}}/api/v1/analytics/hit-rate?from=2026-01-01&to=2026-06-30
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.report" == "hit-rate"
jsonpath "$.from" == "2026-01-01"
jsonpath "$.by" == "all"
jsonpath "$.groups[0].submitted" == 6
jsonpath "$.groups[0].won" == 3
jsonpath "$.groups[0].lost" == 3
jsonpath "$.groups[0].rate" == 0.5

GET {{base_url}}/api/v1/analytics/hit-rate?from=2026-01-01&to=2026-06-30&by=sector
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.groups[0].sector" == "energy"
jsonpath "$.groups[0].submitted" == 6

# A period with nothing in it has no group.
GET {{base_url}}/api/v1/analytics/hit-rate?from=2025-01-01&to=2025-06-30
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.groups" count == 0

GET {{base_url}}/api/v1/analytics/awarded-value?from=2026-01-01&to=2026-06-30
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.report" == "awarded-value"
jsonpath "$.groups[0].count" == 3
jsonpath "$.groups[0].values[0].currency" == "USD"
jsonpath "$.groups[0].values[0].amount" == "300.00"

GET {{base_url}}/api/v1/analytics/bid-cost?from=2026-01-01&to=2026-06-30
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.report" == "bid-cost"
jsonpath "$.groups[0].count" == 6
jsonpath "$.groups[0].hours_average" == "2.00"
jsonpath "$.groups[0].categories[0].category" == "travel"

GET {{base_url}}/api/v1/analytics/outcome-reasons?from=2026-01-01&to=2026-06-30
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.report" == "outcome-reasons"
jsonpath "$.groups[0].final_state" == "lost"
jsonpath "$.groups[0].reason_category" == "price"
jsonpath "$.groups[0].count" == 3

GET {{base_url}}/api/v1/analytics/competitors?from=2026-01-01&to=2026-06-30
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.report" == "competitors"
jsonpath "$.groups[0].name" == "Acme"
jsonpath "$.groups[0].appearances" == 6

# A Contracts member of any level reads a report without an admin role.
GET {{base_url}}/api/v1/analytics/pipeline
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
x-departments: {{contracts_department}}:preparator
HTTP 200

# A reader who holds none of the three standings is refused, and the Catalog is asked only of that reader.
GET {{base_url}}/api/v1/analytics/pipeline
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
x-departments: {{other_department}}:approver
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

GET {{base_url}}/api/v1/analytics/pipeline
x-tenant-id: {{seeded_tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: member
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

# No identity.
GET {{base_url}}/api/v1/analytics/pipeline
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

# A tenant whose read model is not seeded asks the caller to retry, for each report.
GET {{base_url}}/api/v1/analytics/pipeline
x-tenant-id: {{report_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 503
[Asserts]
header "Retry-After" == "30"
jsonpath "$.errorCode" == "READ_MODEL_SEEDING"

GET {{base_url}}/api/v1/analytics/hit-rate?from=2026-01-01&to=2026-06-30
x-tenant-id: {{report_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 503
[Asserts]
jsonpath "$.errorCode" == "READ_MODEL_SEEDING"

GET {{base_url}}/api/v1/analytics/awarded-value?from=2026-01-01&to=2026-06-30
x-tenant-id: {{report_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 503
[Asserts]
jsonpath "$.errorCode" == "READ_MODEL_SEEDING"

GET {{base_url}}/api/v1/analytics/bid-cost?from=2026-01-01&to=2026-06-30
x-tenant-id: {{report_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 503
[Asserts]
jsonpath "$.errorCode" == "READ_MODEL_SEEDING"

GET {{base_url}}/api/v1/analytics/outcome-reasons?from=2026-01-01&to=2026-06-30
x-tenant-id: {{report_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 503
[Asserts]
jsonpath "$.errorCode" == "READ_MODEL_SEEDING"

GET {{base_url}}/api/v1/analytics/competitors?from=2026-01-01&to=2026-06-30
x-tenant-id: {{report_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 503
[Asserts]
jsonpath "$.errorCode" == "READ_MODEL_SEEDING"

# A deleted tenant is not found, whatever the report.
DELETE {{base_url}}/api/v1/internal/tenants/{{report_deleted_tenant}}/read-model
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{report_deleted_tenant}}
x-forwarded-client-cert: {{xfcc_tender_departure}}
HTTP 204

GET {{base_url}}/api/v1/analytics/pipeline
x-tenant-id: {{report_deleted_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "TENANT_NOT_FOUND"

# Refusals of the request: an unknown report, a parameter the report does not take, a missing or malformed period, a period
# the wrong way round or over ten years, an unknown grouping, a repeated or empty value, and a base total on a report
# that carries no money.
GET {{base_url}}/api/v1/analytics/funnel
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/pipeline?from=2026-01-01&to=2026-06-30
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/pipeline?by=sector
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/hit-rate
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/hit-rate?from=2026-01-01
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/hit-rate?from=January&to=2026-06-30
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/hit-rate?from=2026-06-30&to=2026-01-01
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/hit-rate?from=2010-01-01&to=2026-06-30
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/hit-rate?from=2026-01-01&to=2026-06-30&by=owner
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/hit-rate?from=2026-01-01&from=2026-02-01&to=2026-06-30
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/hit-rate?from=2026-01-01&to=2026-06-30&base_total=true
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/outcome-reasons?from=2026-01-01&to=2026-06-30&by=sector
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/competitors?from=2026-01-01&to=2026-06-30&base_total=true
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/analytics/awarded-value?from=2026-01-01&to=2026-06-30&base_total=maybe
x-tenant-id: {{seeded_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
