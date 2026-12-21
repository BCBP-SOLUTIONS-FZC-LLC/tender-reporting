package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	pgdomain "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

var ErrNoTx = errors.New("postgres: no transaction in context")

type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type txKey struct{}

// TxFrom returns the transaction a Transactor put in the context.
func TxFrom(ctx context.Context) (pgx.Tx, bool) {
	tx, ok := ctx.Value(txKey{}).(pgx.Tx)
	return tx, ok
}

// Exec runs fn in the transaction of the context, or on a pooled connection. A database that does not answer is a 503.
func Exec(ctx context.Context, pool *pgcommon.Pool, fn func(DBTX) error) error {
	if tx, ok := TxFrom(ctx); ok {
		return fn(tx)
	}
	err := pool.WithConn(ctx, func(_ context.Context, conn *pgxpool.Conn) error { return fn(conn) })
	if !isCoded(err) && isUnavailable(err) {
		return errcode.Wrap(errcode.ServiceUnavailable, "", err)
	}
	return err //nolint:wrapcheck // the caller names the operation
}

func isUnavailable(err error) bool {
	return pgcommon.IsDeadlock(err) || pgcommon.IsLockNotAvailable(err) || pgcommon.IsQueryCanceled(err) || pgcommon.IsUnavailable(err)
}

// retry re-runs a transaction function whole after a deadlock (LLD §6.1; build brief rule 8).
var retry = pgcommon.RetryOptions{
	MaxAttempts:    5,
	InitialWait:    10 * time.Millisecond,
	MaxWait:        200 * time.Millisecond,
	Multiplier:     2,
	JitterFraction: 0.25,
}

type Transactor struct {
	pool    *pgcommon.Pool
	metrics port.Metrics
}

var _ port.Transactor = (*Transactor)(nil)

func NewTransactor(pool *pgcommon.Pool, metrics port.Metrics) *Transactor {
	return &Transactor{pool: pool, metrics: metrics}
}

func (t *Transactor) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return t.runWith(ctx, pgx.TxOptions{}, fn, false)
}

func (t *Transactor) RunInTenantTx(ctx context.Context, tenantID uuid.UUID, fn func(ctx context.Context) error) error {
	return t.runWith(WithTenant(ctx, tenantID), pgx.TxOptions{}, fn, false)
}

// RunAsDeletion runs fn under the tenant deletion role, which only this transaction holds (LLD §6.1, §7.1).
func (t *Transactor) RunAsDeletion(ctx context.Context, tenantID uuid.UUID, fn func(ctx context.Context) error) error {
	return t.runWith(WithTenant(ctx, tenantID), pgx.TxOptions{}, fn, true)
}

// RunInSnapshot runs fn in one read-only repeatable-read transaction of the tenant (LLD §4.3 item 1).
func (t *Transactor) RunInSnapshot(ctx context.Context, tenantID uuid.UUID, fn func(ctx context.Context) error) error {
	return t.runWith(WithTenant(ctx, tenantID), pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, fn, false)
}

func (t *Transactor) runWith(ctx context.Context, opts pgx.TxOptions, fn func(ctx context.Context) error, deletion bool) error {
	err := pgcommon.RunInTxWithRetryOpts(ctx, t.pool, opts, retry, func(ctx context.Context, tx pgx.Tx) error {
		if deletion {
			if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+RoleDeletion); err != nil {
				return fmt.Errorf("take the deletion role: %w", err)
			}
		}
		return fn(context.WithValue(ctx, txKey{}, tx))
	})
	return t.classify(err)
}

// classify gives a database error its catalogue code. A deadlock or lock timeout that survived the retries is the
// service's own wait, answered 503, and so is a statement timeout (LLD §7.3). A row-level security refusal counts a
// tenancy violation and answers 500 (LLD §6.1 item 5).
func (t *Transactor) classify(err error) error {
	switch {
	case err == nil:
		return nil
	case isCoded(err):
		return err
	case pgcommon.IsRLSViolation(err):
		t.metrics.SecurityEvent("tenancy_violation")
		return errcode.Wrap(errcode.InternalError, "", err)
	case isUnavailable(err):
		return errcode.Wrap(errcode.ServiceUnavailable, "", err)
	}
	return fmt.Errorf("transaction: %w", err)
}

func isCoded(err error) bool {
	_, ok := errcode.As(err)
	return ok
}

// WithTenant sets the tenant of an event, a rebuild or a mesh route, whose context carries no gateway identity.
func WithTenant(ctx context.Context, tenantID uuid.UUID) context.Context {
	if g, ok := pgcommon.GUCSetFromContext(ctx); ok && g.TenantID == tenantID.String() {
		return ctx
	}
	return pgcommon.WithGUCSet(ctx, pgdomain.GUCSet{TenantID: tenantID.String()})
}
