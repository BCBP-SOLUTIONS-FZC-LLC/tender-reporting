//go:build integration

package postgres_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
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

func TestADeadlockThatKeepsHappeningIsRetriedFiveTimesThenAnswers503(t *testing.T) {
	tx := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	runs := 0

	err := tx.RunInTx(context.Background(), func(context.Context) error {
		runs++
		return &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}
	})

	assert.Equal(t, 5, runs, "five attempts, each running the function whole (LLD §6.1)")
	coded, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, errcode.ServiceUnavailable, coded.Code)
}

// A real deadlock between the transaction under test and a second connection: the transaction takes lock A then waits
// for lock B, which the second connection holds; once the transaction waits, the second connection asks for lock A.
// The transaction began waiting first, so its deadlock check fires first and it is the one aborted.
func TestADeadlockBetweenTwoConnectionsRerunsTheTransactionFunctionWhole(t *testing.T) {
	const timeout = 60 * time.Second
	ctx := context.Background()
	lockA := int64(uuid.New().ID())
	lockB := lockA + 1
	tx := postgres.NewTransactor(appPool(t), port.NopMetrics{})

	other := begin(t, postgres.RoleApp, uuid.Nil)
	exec(t, other, `SELECT pg_advisory_xact_lock($1)`, lockB)

	var runs atomic.Int32
	firstHoldsA := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- tx.RunInTx(ctx, func(ctx context.Context) error {
			db, _ := postgres.TxFrom(ctx)
			// The pool's lock timeout (500 ms) would end the wait before the server's deadlock check.
			if _, err := db.Exec(ctx, `SET LOCAL lock_timeout = 0`); err != nil {
				return err
			}
			if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockA); err != nil {
				return err
			}
			if runs.Add(1) == 1 {
				close(firstHoldsA)
			}
			_, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockB)
			return err
		})
	}()
	select {
	case <-firstHoldsA:
	case err := <-result:
		t.Fatalf("the transaction ended before it held a lock: %v", err)
	case <-time.After(timeout):
		t.Fatal("the transaction never took its first lock")
	}
	adm := admin(t)
	require.Eventually(t, func() bool {
		var waiting int
		err := adm.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND objid::bigint = $1`, lockB).Scan(&waiting)
		return err == nil && waiting == 1
	}, timeout, 20*time.Millisecond, "the transaction waits for lock B")

	asksA := make(chan error, 1)
	go func() {
		_, err := other.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockA)
		asksA <- err
	}()
	select {
	case err := <-asksA:
		require.NoError(t, err, "the aborted transaction released lock A")
	case <-time.After(timeout):
		t.Fatal("the second connection never got lock A")
	}
	require.NoError(t, other.Commit(ctx))

	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(timeout):
		t.Fatal("the transaction never finished")
	}
	assert.Equal(t, int32(2), runs.Load(), "the deadlock aborted the first run and the function ran again whole")
}

func TestOnlyTheAPIRoleCanTakeTheDeletionRole(t *testing.T) {
	pool, err := openPool(t, postgres.RoleWorker, postgres.PoolSpec{Name: "worker", Role: postgres.RoleWorker, TenantScoped: true}, testDatabase)
	require.NoError(t, err)

	err = postgres.NewTransactor(pool, port.NopMetrics{}).RunAsDeletion(context.Background(), newID(), func(context.Context) error { return nil })

	assert.ErrorContains(t, err, "take the deletion role")
}
