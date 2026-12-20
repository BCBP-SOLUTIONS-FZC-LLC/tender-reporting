//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

func TestExecUsesTheTransactionOfTheContextAndOtherwiseAPooledConnection(t *testing.T) {
	pool := appPool(t)
	tx := postgres.NewTransactor(pool, port.NopMetrics{})

	var pooled int
	require.NoError(t, postgres.Exec(context.Background(), pool, func(db postgres.DBTX) error {
		return db.QueryRow(context.Background(), `SELECT 1`).Scan(&pooled)
	}))
	assert.Equal(t, 1, pooled)

	var inTx bool
	require.NoError(t, tx.RunInTx(context.Background(), func(ctx context.Context) error {
		return postgres.Exec(ctx, pool, func(db postgres.DBTX) error {
			_, ok := postgres.TxFrom(ctx)
			inTx = ok
			_, err := db.Exec(ctx, `SELECT 1`)
			return err
		})
	}))
	assert.True(t, inTx)
}

func TestExecAnswers503WhenTheStatementIsCancelled(t *testing.T) {
	// Outside a transaction the pool applies no statement timeout, so the statement sets its own.
	err := postgres.Exec(context.Background(), appPool(t), func(conn postgres.DBTX) error {
		_, err := conn.Exec(context.Background(), `SET statement_timeout = '50ms'; SELECT pg_sleep(30)`)
		return err
	})

	coded, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, errcode.ServiceUnavailable, coded.Code)
}

func TestExecPassesAnOrdinaryErrorThrough(t *testing.T) {
	err := postgres.Exec(context.Background(), appPool(t), func(conn postgres.DBTX) error {
		_, err := conn.Exec(context.Background(), `SELECT * FROM no_such_table`)
		return err
	})

	var pe *pgconn.PgError
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, "42P01", pe.Code)
}

func TestOnlyTheAPIRoleCanTakeTheDeletionRole(t *testing.T) {
	pool, err := openPool(t, postgres.RoleWorker, postgres.PoolSpec{Name: "worker", Role: postgres.RoleWorker, TenantScoped: true}, testDatabase)
	require.NoError(t, err)

	err = postgres.NewTransactor(pool, port.NopMetrics{}).RunAsDeletion(context.Background(), newID(), func(context.Context) error { return nil })

	assert.ErrorContains(t, err, "take the deletion role")
}
