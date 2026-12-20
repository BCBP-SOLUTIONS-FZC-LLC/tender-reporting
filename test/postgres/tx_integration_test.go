//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"strings"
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

func TestRunInTxRunsInOneTransactionOfTheContextTenantAndRollsBackOnError(t *testing.T) {
	ctx := context.Background()
	tenant := newID()
	table := "tx_probe_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	adm := admin(t)
	_, err := adm.Exec(ctx, `CREATE TABLE `+table+` (n int); GRANT ALL ON `+table+` TO `+postgres.RoleApp)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin(t).Exec(context.Background(), `DROP TABLE IF EXISTS `+table) })
	tx := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	boom := errors.New("boom")

	err = tx.RunInTx(postgres.WithTenant(ctx, tenant), func(ctx context.Context) error {
		db, ok := postgres.TxFrom(ctx)
		require.True(t, ok, "the function sees the transaction through its context")
		var seen string
		require.NoError(t, db.QueryRow(ctx, `SELECT current_setting('app.tenant_id')`).Scan(&seen))
		assert.Equal(t, tenant.String(), seen, "the transaction is the tenant's")
		_, err := db.Exec(ctx, `INSERT INTO `+table+` VALUES (1)`)
		require.NoError(t, err)
		return boom
	})

	require.ErrorIs(t, err, boom)
	var rows int
	require.NoError(t, adm.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&rows))
	assert.Zero(t, rows, "an error rolls the transaction back")

	require.NoError(t, tx.RunInTx(postgres.WithTenant(ctx, tenant), func(ctx context.Context) error {
		db, _ := postgres.TxFrom(ctx)
		_, err := db.Exec(ctx, `INSERT INTO `+table+` VALUES (2)`)
		return err
	}))
	require.NoError(t, adm.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&rows))
	assert.Equal(t, 1, rows, "a nil return commits")
}

func TestExecAnswers503WhenTheStatementIsCancelled(t *testing.T) {
	lockKey := int64(uuid.New().ID())
	holder := begin(t, postgres.RoleApp, uuid.Nil)
	exec(t, holder, `SELECT pg_advisory_xact_lock($1)`, lockKey)
	coded := errcode.New(errcode.ValidationFailed, "")
	cases := []struct {
		name string
		fn   func(conn postgres.DBTX) error
		want errcode.Code
	}{
		{
			// Outside a transaction the pool applies no statement timeout, so the statement sets its own.
			name: "cancelled statement",
			fn: func(conn postgres.DBTX) error {
				_, err := conn.Exec(context.Background(), `SET statement_timeout = '50ms'; SELECT pg_sleep(30)`)
				return err
			},
			want: errcode.ServiceUnavailable,
		},
		{
			name: "lock timeout against a lock another connection holds",
			fn: func(conn postgres.DBTX) error {
				if _, err := conn.Exec(context.Background(), `SET lock_timeout = '50ms'`); err != nil {
					return err
				}
				_, err := conn.Exec(context.Background(), `SELECT pg_advisory_lock($1)`, lockKey)
				return err
			},
			want: errcode.ServiceUnavailable,
		},
		{
			name: "deadlock",
			fn:   func(postgres.DBTX) error { return &pgconn.PgError{Code: "40P01", Message: "deadlock detected"} },
			want: errcode.ServiceUnavailable,
		},
		{
			name: "database shutting down",
			fn:   func(postgres.DBTX) error { return &pgconn.PgError{Code: "57P01", Message: "terminating connection"} },
			want: errcode.ServiceUnavailable,
		},
		{
			name: "an error that already has a code",
			fn:   func(postgres.DBTX) error { return coded },
			want: errcode.ValidationFailed,
		},
	}
	pool := appPool(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := postgres.Exec(context.Background(), pool, tc.fn)

			got, ok := errcode.As(err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tc.want, got.Code)
		})
	}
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
