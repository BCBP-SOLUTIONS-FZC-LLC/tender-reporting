// Package tenant serves the three mesh routes: the rebuild request, the rebuild status and the deletion of a tenant's read
// model (LLD §2.3 items 4.1 and 9, §4.7).
package tenant

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

const (
	// deleteBatch is the rows per table of one deletion transaction, and deleteBudget how long a request deletes before it
	// answers 503 with rows left (LLD §2.3 item 9).
	deleteBatch  = 1000
	deleteBudget = 8 * time.Second
)

type Service struct {
	tx     port.Transactor
	states port.TenantStates
	rm     port.ReadModel
	clock  port.Clock
}

func New(tx port.Transactor, states port.TenantStates, rm port.ReadModel, clock port.Clock) *Service {
	return &Service{tx: tx, states: states, rm: rm, clock: clock}
}

// RequestRebuild records the request and answers the generation the rebuild will build. A deleted tenant is never
// rebuilt (LLD §4.7).
func (s *Service) RequestRebuild(ctx context.Context, tenantID uuid.UUID, cutoff *time.Time) (int32, error) {
	var next int32
	err := s.tx.RunInTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var requested bool
		var err error
		next, requested, err = s.states.RequestRebuild(ctx, tenantID, cutoff)
		if err == nil && !requested {
			return errcode.New(errcode.TenantDeleted, "")
		}
		return err //nolint:wrapcheck // named below
	})
	if err != nil {
		return 0, fmt.Errorf("request a rebuild: %w", err)
	}
	return next, nil
}

// Status reads the tenant's rebuild state; a tenant with no row is unknown (LLD §4.7).
func (s *Service) Status(ctx context.Context, tenantID uuid.UUID) (port.TenantState, error) {
	var state port.TenantState
	err := s.tx.RunInTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var found bool
		var err error
		state, found, err = s.states.Get(ctx, tenantID)
		if err == nil && !found {
			return errcode.New(errcode.TenantNotFound, "")
		}
		return err //nolint:wrapcheck // named below
	})
	if err != nil {
		return port.TenantState{}, fmt.Errorf("read the rebuild status: %w", err)
	}
	return state, nil
}

// Delete sets the deletion marker under the exclusive lock, which waits for the event and rebuild-page transactions in
// flight, then deletes the tenant's rows in batches, each in its own transaction, until none is left or the budget is
// spent. A repeat resumes (LLD §2.3 item 9).
func (s *Service) Delete(ctx context.Context, tenantID uuid.UUID) error {
	started := s.clock.Now()
	err := s.tx.RunAsDeletion(ctx, tenantID, func(ctx context.Context) error {
		if _, _, err := s.states.LockForUpdate(ctx, tenantID); err != nil {
			return fmt.Errorf("lock tenant_state: %w", err)
		}
		return s.states.MarkDeleted(ctx, tenantID) //nolint:wrapcheck // named below
	})
	if err != nil {
		return fmt.Errorf("set the deletion marker: %w", err)
	}
	for {
		more := false
		err := s.tx.RunAsDeletion(ctx, tenantID, func(ctx context.Context) error {
			var err error
			more, err = s.rm.Purge(ctx, tenantID, true, deleteBatch)
			return err //nolint:wrapcheck // named below
		})
		if err != nil {
			return fmt.Errorf("delete the read model: %w", err)
		}
		if !more {
			return nil
		}
		if s.clock.Now().Sub(started) >= deleteBudget {
			return errcode.New(errcode.ServiceUnavailable, "Rows are left; repeat the request.")
		}
	}
}
