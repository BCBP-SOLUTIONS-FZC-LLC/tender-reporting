// Package ingest applies the commands of a consumed event to the tenant's generations (LLD §2.3, §5.1).
package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// ErrTenantDeleted is returned for an event of a deleted tenant. The caller ends the event's transaction with it, so
// the event is dropped without an inbox row (LLD §2.3 item 9).
var ErrTenantDeleted = errors.New("ingest: tenant deleted")

type Service struct {
	rm      port.ReadModel
	metrics port.Metrics
	clock   port.Clock
}

func New(rm port.ReadModel, metrics port.Metrics, clock port.Clock) *Service {
	return &Service{rm: rm, metrics: metrics, clock: clock}
}

// Apply runs in the event's transaction. It applies cmds to the current generation and, during a rebuild, to the
// rebuilding one.
func (s *Service) Apply(ctx context.Context, tenantID uuid.UUID, stream readmodel.Stream, eventTime time.Time, cmds []readmodel.Command) error {
	gate, err := s.gate(ctx, tenantID)
	if err != nil {
		return err
	}
	if gate.DeletedAt != nil {
		s.metrics.EventDropped("deleted_tenant")
		return ErrTenantDeleted
	}
	// LLD §2.3 item 6: only Tender events carry the restore's sequence numbers; the engine's task events do not.
	if stream == readmodel.StreamTender && gate.RestoreCutoff != nil && eventTime.Before(*gate.RestoreCutoff) {
		s.metrics.EventDropped("cutoff")
		return nil
	}
	generations := []int32{gate.CurrentGeneration}
	if gate.RebuildingGeneration != nil {
		generations = append(generations, *gate.RebuildingGeneration)
	}
	for _, generation := range generations {
		for _, cmd := range cmds {
			if err := s.rm.Apply(ctx, tenantID, generation, cmd); err != nil {
				return fmt.Errorf("apply to generation %d: %w", generation, err)
			}
		}
	}
	if err := s.rm.RaiseLastApplied(ctx, tenantID, eventTime); err != nil {
		return fmt.Errorf("raise last_applied_at: %w", err)
	}
	s.metrics.EventApplyLag(string(stream), s.clock.Now().Sub(eventTime))
	return nil
}

// gate reads the tenant's row under the shared lock. The first event of a tenant with no row inserts it and requests
// the seed rebuild before it applies itself (LLD §2.3 item 8).
func (s *Service) gate(ctx context.Context, tenantID uuid.UUID) (port.TenantGate, error) {
	gate, found, err := s.rm.LockTenant(ctx, tenantID)
	if err != nil {
		return gate, fmt.Errorf("lock tenant_state: %w", err)
	}
	if found {
		return gate, nil
	}
	if err := s.rm.RequestFirstRebuild(ctx, tenantID); err != nil {
		return gate, fmt.Errorf("request the first rebuild: %w", err)
	}
	gate, found, err = s.rm.LockTenant(ctx, tenantID)
	if err != nil {
		return gate, fmt.Errorf("lock tenant_state: %w", err)
	}
	if !found {
		return gate, errors.New("ingest: tenant_state row missing after its insert")
	}
	return gate, nil
}
