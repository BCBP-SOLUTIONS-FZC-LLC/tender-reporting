// Package state reads and changes the tenant_state row: the generations, the rebuild lease and request, the restore cutoff
// and the deletion marker (LLD §2.3, §3.1).
package state

import (
	"context"
	"errors"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/state/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

type Store struct {
	pool *pgcommon.Pool
}

var _ port.TenantStates = (*Store)(nil)

func New(pool *pgcommon.Pool) *Store { return &Store{pool: pool} }

func (s *Store) run(ctx context.Context, fn func(q *sqlcgen.Queries) error) error {
	return postgres.Exec(ctx, s.pool, func(db postgres.DBTX) error { return fn(sqlcgen.New(db)) })
}

func generation(g pgtype.Int4) *int32 {
	if !g.Valid {
		return nil
	}
	return &g.Int32
}

func (s *Store) Get(ctx context.Context, tenantID uuid.UUID) (port.TenantState, bool, error) {
	var out port.TenantState
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.GetTenantState(ctx, tenantID)
		if err != nil {
			return err //nolint:wrapcheck // the caller names the operation
		}
		out = port.TenantState{
			TenantID: row.TenantID, CurrentGeneration: row.CurrentGeneration, RebuildingGeneration: generation(row.RebuildingGeneration),
			NextGeneration: row.NextGeneration, RebuildRequestedAt: row.RebuildRequestedAt, RebuildLeaseUntil: row.RebuildLeaseUntil,
			RestoreCutoff: row.RestoreCutoff, SeededAt: row.SeededAt, LastAppliedAt: row.LastAppliedAt, DeletedAt: row.DeletedAt,
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, false, nil
	}
	return out, err == nil, err
}

func (s *Store) Claim(ctx context.Context, leaseSeconds, max int) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		var err error
		out, err = q.ClaimRebuildRequests(ctx, sqlcgen.ClaimRebuildRequestsParams{LeaseSeconds: int32(leaseSeconds), MaxTenants: int32(max)}) //nolint:gosec // small configured counts
		return err                                                                                                                            //nolint:wrapcheck // the caller names the operation
	})
	return out, err
}

func (s *Store) SeedingAge(ctx context.Context) (time.Duration, error) {
	var age time.Duration
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.ReportingGauges(ctx)
		age = time.Duration(row.OldestSeedingAgeSeconds * float64(time.Second))
		return err //nolint:wrapcheck // the caller names the operation
	})
	return age, err
}

func (s *Store) ExtendLease(ctx context.Context, tenantID uuid.UUID, gen int32, leaseSeconds int) (bool, error) {
	var rows int64
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		var err error
		rows, err = q.ExtendRebuildLease(ctx, sqlcgen.ExtendRebuildLeaseParams{LeaseSeconds: int32(leaseSeconds), TenantID: tenantID, Generation: pgtype.Int4{Int32: gen, Valid: true}}) //nolint:gosec // a configured lease
		return err                                                                                                                                                                       //nolint:wrapcheck // the caller names the operation
	})
	return rows > 0, err
}

func (s *Store) LockForUpdate(ctx context.Context, tenantID uuid.UUID) (port.TenantGate, bool, error) {
	var gate port.TenantGate
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.LockTenantStateForUpdate(ctx, tenantID)
		if err == nil {
			gate = port.TenantGate{CurrentGeneration: row.CurrentGeneration, RebuildingGeneration: generation(row.RebuildingGeneration), DeletedAt: row.DeletedAt}
		}
		return err //nolint:wrapcheck // the caller names the operation
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return gate, false, nil
	}
	return gate, err == nil, err
}

func (s *Store) Flip(ctx context.Context, tenantID uuid.UUID, gen int32, snapshot *time.Time) (bool, error) {
	var rows int64
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		var err error
		rows, err = q.FlipGeneration(ctx, sqlcgen.FlipGenerationParams{TenantID: tenantID, Generation: pgtype.Int4{Int32: gen, Valid: true}, SnapshotAt: snapshot})
		return err //nolint:wrapcheck // the caller names the operation
	})
	return rows > 0, err
}

func (s *Store) RequestRebuild(ctx context.Context, tenantID uuid.UUID, cutoff *time.Time) (int32, bool, error) {
	var next int32
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		var err error
		next, err = q.RequestRebuild(ctx, sqlcgen.RequestRebuildParams{TenantID: tenantID, Cutoff: cutoff})
		return err //nolint:wrapcheck // the caller names the operation
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return next, err == nil, err
}

func (s *Store) MarkDeleted(ctx context.Context, tenantID uuid.UUID) error {
	return s.run(ctx, func(q *sqlcgen.Queries) error { return q.MarkTenantDeleted(ctx, tenantID) })
}
