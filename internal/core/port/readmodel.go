package port

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
)

// TenantGate is what an event transaction reads from the tenant's tenant_state row (LLD §2.3).
type TenantGate struct {
	CurrentGeneration    int32
	RebuildingGeneration *int32
	RestoreCutoff        *time.Time
	DeletedAt            *time.Time
}

// ReadModel writes the read model inside the transaction of the context. Every call is under the tenant of that
// transaction.
type ReadModel interface {
	// LockTenant reads the tenant's tenant_state row under a shared lock; found is false when the tenant has no row.
	LockTenant(ctx context.Context, tenantID uuid.UUID) (gate TenantGate, found bool, err error)
	// RequestFirstRebuild inserts the row of a tenant seen for the first time, at generation 1, with the seed rebuild
	// requested; two first events insert one row (LLD §2.3 item 8).
	RequestFirstRebuild(ctx context.Context, tenantID uuid.UUID) error
	// Apply applies one command to one generation under the ordering rules of LLD §2.2.
	Apply(ctx context.Context, tenantID uuid.UUID, generation int32, cmd readmodel.Command) error
	// RaiseLastApplied raises last_applied_at to the envelope time when that is later (LLD §3.1).
	RaiseLastApplied(ctx context.Context, tenantID uuid.UUID, at time.Time) error
	// Purge deletes up to batch rows of each read-model table of the tenant: every row when everything is set, else the
	// rows of a generation that is neither current nor rebuilding (LLD §2.3 items 4.4 and 9). more is true when a table
	// gave a whole batch, so a repeat may find more.
	Purge(ctx context.Context, tenantID uuid.UUID, everything bool, batch int) (more bool, err error)
}
