# The three mesh routes of a tenant's read model (LLD §4.7): a rebuild request and its status, for the operator tooling,
# and the deletion of the read model, for the Tender departure job. The blackbox stack runs no worker, so a request
# stays requested; the rebuild itself is covered by the end-to-end suite. {{tenant}} owns the rebuild requests and
# {{departure_tenant}} the deletion, which closes the tenant it deletes.

# A status read of a tenant that never had a row is unknown.
GET {{base_url}}/api/v1/internal/tenants/{{tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
HTTP 404
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "TENANT_NOT_FOUND"

# A request with no body starts a rebuild and names the generation it will build.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
HTTP 202
[Asserts]
jsonpath "$.next_generation" == 2

# A restore cutoff is accepted, and a repeat while the request waits names the same generation.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
Content-Type: application/json
{ "cutoff": "2026-12-01T10:00:00Z" }
HTTP 202
[Asserts]
jsonpath "$.next_generation" == 2

# The status shows the request, the cutoff and no rebuild in progress.
GET {{base_url}}/api/v1/internal/tenants/{{tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
HTTP 200
[Asserts]
jsonpath "$.current_generation" == 1
jsonpath "$.rebuilding_generation" == null
jsonpath "$.rebuild_requested_at" isString
jsonpath "$.restore_cutoff" == "2026-12-01T10:00:00Z"
jsonpath "$.deleted_at" == null

# A body that is not a rebuild request is refused.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
Content-Type: application/json
{ "cutoff": "yesterday" }
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
Content-Type: application/json
{ "cutoff": null }
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
Content-Type: application/json
{ "unknown": 1 }
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# No identity.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/rebuild
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

# A mesh caller outside the route's allow-list: the gateway and the departure job do not rebuild.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{tenant}}
x-forwarded-client-cert: {{xfcc_gateway}}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "CALLER_NOT_ADMITTED"

GET {{base_url}}/api/v1/internal/tenants/{{tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{tenant}}
x-forwarded-client-cert: {{xfcc_tender_departure}}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "CALLER_NOT_ADMITTED"

# An admitted caller that is not the system user.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/rebuild
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
x-tenant-id: {{tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

# A path tenant that is not the tenant of the call.
POST {{base_url}}/api/v1/internal/tenants/{{other_tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "TENANT_PATH_MISMATCH"

# The departure job deletes the read model, and a repeat of the request is as done.
DELETE {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/read-model
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{departure_tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "CALLER_NOT_ADMITTED"

DELETE {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/read-model
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{departure_tenant}}
x-forwarded-client-cert: {{xfcc_tender_departure}}
HTTP 204

DELETE {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/read-model
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{departure_tenant}}
x-forwarded-client-cert: {{xfcc_tender_departure}}
HTTP 204

# The deleted tenant shows its marker and takes no rebuild.
GET {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{departure_tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
HTTP 200
[Asserts]
jsonpath "$.deleted_at" isString

POST {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/rebuild
x-user-id: iam-system
x-tenant-roles: iam-system
x-tenant-id: {{departure_tenant}}
x-forwarded-client-cert: {{xfcc_operator}}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "TENANT_DELETED"
