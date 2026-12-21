//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
)

func newID() uuid.UUID { return uuid.Must(uuid.NewV7()) }

// connect opens a connection as role. The connection closes with the test.
func connect(t *testing.T, role string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), roleDSN(role))
	require.NoError(t, err, role)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// begin opens a transaction as role with app.tenant_id set to tenant, the way the pool's setting provider does. The
// transaction rolls back with the test unless the test commits it first.
func begin(t *testing.T, role string, tenant uuid.UUID) pgx.Tx {
	t.Helper()
	tx, err := connect(t, role).Begin(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if tenant != uuid.Nil {
		_, err = tx.Exec(context.Background(), `SELECT set_config('app.tenant_id', $1, true)`, tenant.String())
		require.NoError(t, err)
	}
	return tx
}

// commitAs runs fn in a committed transaction of role for tenant.
func commitAs(t *testing.T, role string, tenant uuid.UUID, fn func(tx pgx.Tx)) {
	t.Helper()
	tx := begin(t, role, tenant)
	fn(tx)
	require.NoError(t, tx.Commit(context.Background()))
}

func exec(t *testing.T, tx pgx.Tx, sql string, args ...any) {
	t.Helper()
	_, err := tx.Exec(context.Background(), sql, args...)
	require.NoError(t, err, sql)
}

// tryExec runs a statement and returns its error. Inside a transaction a failed statement aborts it, so a test that
// expects a failure runs it last or in a transaction of its own.
func tryExec(tx pgx.Tx, sql string, args ...any) error {
	_, err := tx.Exec(context.Background(), sql, args...)
	return err
}

func sqlState(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

func count(t *testing.T, tx pgx.Tx, sql string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, tx.QueryRow(context.Background(), sql, args...).Scan(&n), sql)
	return n
}

// openPool opens a pool of the service as role, through the adapter's own Open and its role check.
func openPool(t *testing.T, role string, spec postgres.PoolSpec, db config.Database) (*pgcommon.Pool, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "dsn")
	require.NoError(t, os.WriteFile(file, []byte(roleDSN(role)), 0o600))
	spec.URLFile = config.SecretFile(file)
	if spec.MaxConns == 0 {
		spec.MaxConns = 5
	}
	pool, err := postgres.Open(context.Background(), spec, db, nopLog{})
	if err == nil {
		t.Cleanup(pool.Close)
	}
	return pool, err
}

var testDatabase = config.Database{StatementTimeout: 10 * time.Second, LockTimeout: 500 * time.Millisecond}

func appPool(t *testing.T) *pgcommon.Pool {
	t.Helper()
	pool, err := openPool(t, postgres.RoleApp, postgres.PoolSpec{Name: "app", Role: postgres.RoleApp, TenantScoped: true}, testDatabase)
	require.NoError(t, err)
	return pool
}

// tenantTables is every table with row-level security, with a statement that inserts one row for a tenant.
func tenantTables() []struct{ table, insert string } {
	return []struct{ table, insert string }{
		{"tenant_state", `INSERT INTO tenant_state (tenant_id) VALUES ($1)`},
		{"rm_tender", `INSERT INTO rm_tender (tenant_id, generation, tender_id) VALUES ($1, 1, gen_random_uuid())`},
		{"rm_deliverable", `INSERT INTO rm_deliverable (tenant_id, generation, deliverable_id, tender_id, state, occurred_at, seq)
			VALUES ($1, 1, gen_random_uuid(), gen_random_uuid(), 'open', now(), 1)`},
		{"rm_section", `INSERT INTO rm_section (tenant_id, generation, section_id, tender_id, deliverable_id, section_state, occurred_at, seq)
			VALUES ($1, 1, gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), 'open', now(), 1)`},
		{"rm_record", `INSERT INTO rm_record (tenant_id, generation, record_id, record_type, tender_id, occurred_at, seq)
			VALUES ($1, 1, gen_random_uuid(), 'decision', gen_random_uuid(), now(), 1)`},
		{"rm_outcome", `INSERT INTO rm_outcome (tenant_id, generation, outcome_id, tender_id, final_state, closed_on, record_version, seq)
			VALUES ($1, 1, gen_random_uuid(), gen_random_uuid(), 'won', current_date, 1, 1)`},
		{"rm_task", `INSERT INTO rm_task (tenant_id, generation, task_id, tender_id, stage_id, node_key, department_id)
			VALUES ($1, 1, gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), 'n', gen_random_uuid())`},
		{"rm_exchange_rates", `INSERT INTO rm_exchange_rates (tenant_id, generation, settings_version) VALUES ($1, 1, 1)`},
	}
}

// seed commits one row in every tenant table for tenant, as tr_worker.
func seed(t *testing.T, tenant uuid.UUID) {
	t.Helper()
	commitAs(t, postgres.RoleWorker, tenant, func(tx pgx.Tx) {
		for _, in := range tenantTables() {
			exec(t, tx, in.insert, tenant)
		}
	})
}

func newDatabase(t *testing.T) string {
	t.Helper()
	name := "rt_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err := admin(t).Exec(context.Background(), `CREATE DATABASE `+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin(t).Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	})
	return strings.Replace(suite.adminDSN, "/"+database+"?", "/"+name+"?", 1)
}
