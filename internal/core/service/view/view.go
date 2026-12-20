// Package view serves a Tender's progress view and the workload views (LLD §2.4, §2.6, §4.5, §4.6): the reader's standing,
// the tenant's read model and its restricted Tenders, and the open tasks of the engine or of a department.
package view

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// seedingRetry is the Retry-After of a tenant whose first rebuild has not finished (LLD §4.3 item 3).
const seedingRetry = 30 * time.Second

// maxEnginePages bounds the pages read of one status of the engine's list, so a list that never ends is cut and
// reported as truncated (LLD §4.6).
const maxEnginePages = 10

// engineBudget bounds the engine reads of one request (LLD §4.6, §7.3).
const engineBudget = 10 * time.Second

type Deps struct {
	// EngineBudget overrides the overall budget of the engine reads of one request; zero means 10 seconds.
	EngineBudget time.Duration

	Tx          port.Transactor
	States      port.TenantStates
	Store       port.ViewStore
	ACL         port.TenderACL
	Departments port.Departments
	Engine      port.ReaderTasks
}

type Service struct{ d Deps }

func New(d Deps) *Service {
	if d.EngineBudget == 0 {
		d.EngineBudget = engineBudget
	}
	return &Service{d: d}
}

// gate is what a view reads of the tenant's state row, in the transaction of the read.
type gate struct {
	generation int32
	asOf       time.Time
}

// open reads the tenant's state (LLD §4.3 items 2 and 3).
func (s *Service) open(ctx context.Context, tenantID uuid.UUID) (gate, error) {
	state, found, err := s.d.States.Get(ctx, tenantID)
	switch {
	case err != nil:
		return gate{}, fmt.Errorf("read the tenant state: %w", err)
	case found && state.DeletedAt != nil:
		return gate{}, errcode.New(errcode.TenantNotFound, "")
	case !found || state.SeededAt == nil:
		return gate{}, errcode.New(errcode.ReadModelSeeding, "").WithRetryAfter(seedingRetry)
	}
	asOf := *state.SeededAt
	if state.LastAppliedAt != nil {
		asOf = *state.LastAppliedAt
	}
	return gate{generation: state.CurrentGeneration, asOf: asOf.UTC()}, nil
}

// grants asks which restricted Tenders the reader holds a grant on, in batches of at most 50 (LLD §2.4 item 3).
func (s *Service) grants(ctx context.Context, id identity.Identity, restricted []uuid.UUID) ([]uuid.UUID, error) {
	granted := []uuid.UUID{}
	for batch := range slices.Chunk(restricted, port.MaxGrantBatch) {
		got, err := s.d.ACL.GrantedTenders(ctx, id.TenantID, id.UserID, batch)
		if err != nil {
			return nil, fmt.Errorf("check grants: %w", err)
		}
		granted = append(granted, got...)
	}
	return granted, nil
}
