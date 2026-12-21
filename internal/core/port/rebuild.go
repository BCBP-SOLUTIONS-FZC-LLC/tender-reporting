package port

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
)

// The two reasons a rebuild stops without failing (LLD §2.3 item 7).
var (
	// ErrTenantDeleted means the tenant's deletion marker is set.
	ErrTenantDeleted = errors.New("rebuild: tenant deleted")
	// ErrLeaseLost means another runner holds the tenant under a newer generation.
	ErrLeaseLost = errors.New("rebuild: lease lost")
)

// TenantState is a tenant's tenant_state row as the rebuild status route and the runner read it (LLD §3.1).
type TenantState struct {
	TenantID             uuid.UUID
	CurrentGeneration    int32
	RebuildingGeneration *int32
	NextGeneration       int32
	RebuildRequestedAt   *time.Time
	RebuildLeaseUntil    *time.Time
	RestoreCutoff        *time.Time
	SeededAt             *time.Time
	LastAppliedAt        *time.Time
	DeletedAt            *time.Time
}

// TenantStates reads and changes tenant_state inside the transaction of the context, or on a pooled connection when it
// holds none.
type TenantStates interface {
	// Get reads the tenant's row; found is false when the tenant has none.
	Get(ctx context.Context, tenantID uuid.UUID) (state TenantState, found bool, err error)
	// Claim hands up to max due tenants to this runner under a fresh lease, each with a new rebuilding generation (LLD
	// §2.3 item 4.1). It reads no tenant row of its own.
	Claim(ctx context.Context, leaseSeconds, max int) ([]uuid.UUID, error)
	// SeedingAge is the age of the oldest tenant whose first rebuild has not flipped, zero when none is seeding (LLD
	// §7.1 item 2).
	SeedingAge(ctx context.Context) (time.Duration, error)
	// ExtendLease extends the lease of the rebuild holding the generation; false means it no longer holds it, or the
	// tenant is deleted.
	ExtendLease(ctx context.Context, tenantID uuid.UUID, generation int32, leaseSeconds int) (bool, error)
	// LockForUpdate reads the row under an exclusive lock, which waits for every event transaction in flight (LLD §2.3
	// item 3).
	LockForUpdate(ctx context.Context, tenantID uuid.UUID) (gate TenantGate, found bool, err error)
	// Flip makes the generation current and clears the lease; snapshot, when set and later, raises last_applied_at. False
	// means the row no longer rebuilds that generation.
	Flip(ctx context.Context, tenantID uuid.UUID, generation int32, snapshot *time.Time) (bool, error)
	// RequestRebuild records a rebuild request, creating the row of an unknown tenant, and raises the restore cutoff to a
	// later one. requested is false for a deleted tenant.
	RequestRebuild(ctx context.Context, tenantID uuid.UUID, cutoff *time.Time) (nextGeneration int32, requested bool, err error)
	// MarkDeleted sets the deletion marker, creating the row when absent, and clears the lease and the request.
	MarkDeleted(ctx context.Context, tenantID uuid.UUID) error
}

// ExportPage is one page of one kind of the Tender Service's reporting export (Tender–Reporting contract §4).
type ExportPage struct {
	AsOf       time.Time
	Items      []json.RawMessage
	NextCursor string
}

// TenderExport reads the Tender Service's reporting export.
type TenderExport interface {
	// ExportPage reads one page of a kind; an empty cursor reads the first.
	ExportPage(ctx context.Context, tenantID uuid.UUID, kind, cursor string) (ExportPage, error)
}

// Open task statuses of the engine's task list (Reporting–Workflow Engine contract §5).
const (
	TaskReady      = "READY"
	TaskInProgress = "IN_PROGRESS"
)

// OpenTaskPage is one page of the engine's task list.
type OpenTaskPage struct {
	Items      []readmodel.OpenTask
	NextCursor string
}

// EngineTasks reads the Workflow Engine's open tasks as a system caller.
type EngineTasks interface {
	// OpenTasks reads one page of the tenant's tasks in one status; an empty cursor reads the first.
	OpenTasks(ctx context.Context, tenantID uuid.UUID, status, cursor string) (OpenTaskPage, error)
}
