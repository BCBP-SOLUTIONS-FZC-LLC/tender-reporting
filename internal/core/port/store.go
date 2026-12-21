package port

import (
	"context"

	"github.com/google/uuid"
)

// Transactor runs a function in one database transaction under a tenant (LLD §6.1 item 2). A deadlock re-runs the
// function whole, so it holds no peer call.
type Transactor interface {
	// RunInTx runs fn in one transaction of the tenant in ctx's identity.
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
	// RunInTenantTx runs fn in one transaction of the given tenant, for a mesh route, an event or a rebuild, which carry
	// the tenant without a user identity.
	RunInTenantTx(ctx context.Context, tenantID uuid.UUID, fn func(ctx context.Context) error) error
	// RunInSnapshot runs fn in one read-only repeatable-read transaction of the tenant (LLD §4.3 item 1).
	RunInSnapshot(ctx context.Context, tenantID uuid.UUID, fn func(ctx context.Context) error) error
	// RunAsDeletion runs fn in one transaction of the tenant under the deletion role (LLD §7.1).
	RunAsDeletion(ctx context.Context, tenantID uuid.UUID, fn func(ctx context.Context) error) error
}
