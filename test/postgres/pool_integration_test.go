//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

func TestEachWorkloadOpensItsPoolAsItsOwnRole(t *testing.T) {
	for _, role := range []string{postgres.RoleApp, postgres.RoleWorker} {
		_, err := openPool(t, role, postgres.PoolSpec{Name: role, Role: role, TenantScoped: true}, testDatabase)
		assert.NoError(t, err, role)
	}
}

func TestAPoolThatConnectedAsAnotherRoleIsRefused(t *testing.T) {
	_, err := openPool(t, postgres.RoleWorker, postgres.PoolSpec{Name: "app", Role: postgres.RoleApp, TenantScoped: true}, testDatabase)

	assert.ErrorIs(t, err, postgres.ErrWrongRole)
}

func TestATenantScopedPoolWhoseRoleBypassesRowLevelSecurityIsRefused(t *testing.T) {
	_, err := openPool(t, roleBypass, postgres.PoolSpec{Name: "app", Role: roleBypass, TenantScoped: true}, testDatabase)

	assert.ErrorIs(t, err, postgres.ErrWrongRole)
	assert.ErrorContains(t, err, "bypasses row-level security")
}

func TestAPoolWithAnUnreadableSecretOrAnUnreachableDatabaseIsRefused(t *testing.T) {
	_, err := postgres.Open(context.Background(), postgres.PoolSpec{Name: "app", URLFile: "/nonexistent"}, testDatabase, nopLog{})
	assert.ErrorContains(t, err, "app pool")

	file := filepath.Join(t.TempDir(), "dsn")
	require.NoError(t, os.WriteFile(file, []byte("postgres://tr_app@127.0.0.1:1/none?connect_timeout=1"), 0o600))
	_, err = postgres.Open(context.Background(), postgres.PoolSpec{Name: "app", URLFile: config.SecretFile(file), Role: postgres.RoleApp}, testDatabase, nopLog{})
	assert.Error(t, err)
}

type recordingMetrics struct {
	port.NopMetrics
	events []string
}

func (m *recordingMetrics) SecurityEvent(kind string) { m.events = append(m.events, kind) }

func TestTheTransactorBindsTheTenantTransactionLocal(t *testing.T) {
	pool := appPool(t)
	tx := postgres.NewTransactor(pool, port.NopMetrics{})
	tenant := newID()
	var inside, after string

	err := tx.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		db, ok := postgres.TxFrom(ctx)
		require.True(t, ok)
		return db.QueryRow(ctx, `SELECT current_setting('app.tenant_id', true)`).Scan(&inside)
	})
	require.NoError(t, err)
	after = poolString(t, pool, `SELECT coalesce(current_setting('app.tenant_id', true), '')`)

	assert.Equal(t, tenant.String(), inside)
	assert.Empty(t, after, "the setting does not outlive the transaction")
}

func TestTheTransactorRunsASnapshotReadOnlyAndRepeatableRead(t *testing.T) {
	tx := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	var level string

	err := tx.RunInSnapshot(context.Background(), newID(), func(ctx context.Context) error {
		db, _ := postgres.TxFrom(ctx)
		return db.QueryRow(ctx, `SHOW transaction_isolation`).Scan(&level)
	})
	require.NoError(t, err)
	assert.Equal(t, "repeatable read", level)

	err = tx.RunInSnapshot(context.Background(), newID(), func(ctx context.Context) error {
		db, _ := postgres.TxFrom(ctx)
		_, err := db.Exec(ctx, `INSERT INTO tenant_state (tenant_id) VALUES (gen_random_uuid())`)
		return err
	})
	assert.Equal(t, "25006", sqlState(err), "a snapshot is read-only")
}

func TestTheDeletionRoleIsHeldOnlyInsideTheDeletionTransaction(t *testing.T) {
	pool := appPool(t)
	tx := postgres.NewTransactor(pool, port.NopMetrics{})
	tenant := newID()
	seed(t, tenant)
	var user string

	err := tx.RunAsDeletion(context.Background(), tenant, func(ctx context.Context) error {
		db, _ := postgres.TxFrom(ctx)
		if err := db.QueryRow(ctx, `SELECT current_user`).Scan(&user); err != nil {
			return err
		}
		_, err := db.Exec(ctx, `DELETE FROM rm_tender`)
		return err
	})

	require.NoError(t, err)
	assert.Equal(t, postgres.RoleDeletion, user)
	assert.Equal(t, postgres.RoleApp, poolString(t, pool, `SELECT current_user`), "the pooled connection is back to the API role")
	check := begin(t, postgres.RoleWorker, tenant)
	assert.Zero(t, count(t, check, `SELECT count(*) FROM rm_tender`))
}

func poolString(t *testing.T, pool *pgcommon.Pool, sql string) string {
	t.Helper()
	var out string
	err := pool.WithConn(context.Background(), func(ctx context.Context, conn *pgxpool.Conn) error {
		return conn.QueryRow(ctx, sql).Scan(&out)
	})
	require.NoError(t, err)
	return out
}

func TestARowLevelSecurityRefusalCountsATenancyViolationAndAnswers500(t *testing.T) {
	metrics := &recordingMetrics{}
	pool, err := openPool(t, postgres.RoleWorker, postgres.PoolSpec{Name: "worker", Role: postgres.RoleWorker, TenantScoped: true}, testDatabase)
	require.NoError(t, err)
	tx := postgres.NewTransactor(pool, metrics)
	tenant, other := newID(), newID()

	err = tx.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		db, _ := postgres.TxFrom(ctx)
		_, err := db.Exec(ctx, `INSERT INTO tenant_state (tenant_id) VALUES ($1)`, other)
		return err
	})

	coded, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, errcode.InternalError, coded.Code)
	assert.Equal(t, []string{"tenancy_violation"}, metrics.events)
}

func TestAStatementTimeoutAnswers503(t *testing.T) {
	db := testDatabase
	db.StatementTimeout = 50 * time.Millisecond
	pool, err := openPool(t, postgres.RoleApp, postgres.PoolSpec{Name: "app", Role: postgres.RoleApp, TenantScoped: true}, db)
	require.NoError(t, err)
	tx := postgres.NewTransactor(pool, port.NopMetrics{})

	err = tx.RunInTx(context.Background(), func(ctx context.Context) error {
		conn, _ := postgres.TxFrom(ctx)
		_, err := conn.Exec(ctx, `SELECT pg_sleep(30)`)
		return err
	})

	coded, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, errcode.ServiceUnavailable, coded.Code)
}

func TestAFunctionErrorThatIsNotADatabaseConditionIsWrapped(t *testing.T) {
	tx := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	boom := errors.New("boom")

	err := tx.RunInTx(context.Background(), func(context.Context) error { return boom })

	assert.ErrorIs(t, err, boom)
}
