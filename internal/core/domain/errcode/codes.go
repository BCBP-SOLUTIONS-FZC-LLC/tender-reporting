package errcode

// The codes of LLD §4.8, with their status and whether a retry may succeed.
var (
	ValidationFailed          = register("VALIDATION_FAILED", 400, false)
	InvalidCursor             = register("INVALID_CURSOR", 400, false)
	IdentityMissing           = register("IDENTITY_MISSING", 401, false)
	RoleInsufficient          = register("ROLE_INSUFFICIENT", 403, false)
	CallerNotAdmitted         = register("CALLER_NOT_ADMITTED", 403, false)
	TenantPathMismatch        = register("TENANT_PATH_MISMATCH", 403, false)
	DenyTenderACLInsufficient = register("DENY_TENDER_ACL_INSUFFICIENT", 403, false)
	TenderNotFound            = register("TENDER_NOT_FOUND", 404, false)
	TenantNotFound            = register("TENANT_NOT_FOUND", 404, false)
	TenantDeleted             = register("TENANT_DELETED", 409, false)
	ReadModelSeeding          = register("READ_MODEL_SEEDING", 503, true)
	DepartmentsUnavailable    = register("DEPARTMENTS_UNAVAILABLE", 503, true)
	TenderACLUnavailable      = register("TENDER_ACL_UNAVAILABLE", 503, true)
	WorkflowEngineUnavailable = register("WORKFLOW_ENGINE_UNAVAILABLE", 503, true)
	ServiceUnavailable        = register("SERVICE_UNAVAILABLE", 503, true)
	InternalError             = register("INTERNAL_ERROR", 500, false)
)
