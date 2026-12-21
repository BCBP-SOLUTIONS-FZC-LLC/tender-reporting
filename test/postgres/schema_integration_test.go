//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/db/migrations"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
)

var serviceTables = []string{"tenant_state", "rm_tender", "rm_deliverable", "rm_section", "rm_record", "rm_outcome", "rm_task", "rm_exchange_rates"}

func TestSchemaHasEveryTableAndTheInbox(t *testing.T) {
	conn := admin(t)

	for _, table := range append([]string{"processed_events"}, serviceTables...) {
		var found bool
		require.NoError(t, conn.QueryRow(context.Background(), `SELECT to_regclass('public.' || $1) IS NOT NULL`, table).Scan(&found))
		assert.True(t, found, table)
	}
	var ext bool
	require.NoError(t, conn.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'btree_gin')`).Scan(&ext))
	assert.True(t, ext, "the combined GIN indexes need btree_gin")
}

func TestSchemaCarriesTheColumnsAndIndexOfVersionZeroPointTwo(t *testing.T) {
	conn := admin(t)
	want := map[string][]string{
		"rm_exchange_rates": {"base_currency", "rates", "settings_version"},
		"rm_deliverable":    {"owner_user_id", "due_at"},
		"rm_outcome":        {"bid_cost_currency", "bid_cost_by_category", "withdrawn_by"},
	}

	for table, columns := range want {
		for _, column := range columns {
			var found bool
			require.NoError(t, conn.QueryRow(context.Background(), `
				SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = $1 AND column_name = $2)`, table, column).Scan(&found))
			assert.True(t, found, table+"."+column)
		}
	}
	var def string
	require.NoError(t, conn.QueryRow(context.Background(), `SELECT indexdef FROM pg_indexes WHERE indexname = 'rm_task_department_idx'`).Scan(&def))
	assert.Contains(t, def, "department_id, due_at, task_id")
	assert.Contains(t, def, "ended_at IS NULL")
}

func TestEveryPrimaryKeyOfTheReadModelLeadsWithTheTenantAndGeneration(t *testing.T) {
	rows, err := admin(t).Query(context.Background(), `
		SELECT c.relname, pg_get_constraintdef(k.oid) FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid
		WHERE k.contype = 'p' AND c.relname LIKE 'rm\_%' ORDER BY c.relname`)
	require.NoError(t, err)
	defer rows.Close()
	n := 0
	for rows.Next() {
		var table, def string
		require.NoError(t, rows.Scan(&table, &def))
		assert.Contains(t, def, "PRIMARY KEY (tenant_id, generation", table)
		n++
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, 7, n)
}

func TestTheChecksRefuseWhatTheDesignForbids(t *testing.T) {
	tenant := newID()
	tx := begin(t, postgres.RoleWorker, tenant)
	exec(t, tx, `SAVEPOINT s1`)
	err := tryExec(tx, `INSERT INTO tenant_state (tenant_id, current_generation, rebuilding_generation) VALUES ($1, 2, 2)`, tenant)
	assert.Equal(t, "23514", sqlState(err), "a rebuilding generation must lie above the current one")
	exec(t, tx, `ROLLBACK TO s1`)

	err = tryExec(tx, `INSERT INTO rm_record (tenant_id, generation, record_id, record_type, tender_id, occurred_at, seq)
		VALUES ($1, 1, $2, 'invoice', $2, now(), 1)`, tenant, uuid.New())
	assert.Equal(t, "23514", sqlState(err), "a record has one of four types")
}

func TestTheDownMigrationRemovesTheTablesAndFunctions(t *testing.T) {
	dsn := newDatabase(t)
	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))
	conn, err := pgx.Connect(context.Background(), dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	down, err := migrations.FS.ReadFile("000001_initial.down.sql")
	require.NoError(t, err)

	_, err = conn.Exec(context.Background(), string(down))

	require.NoError(t, err)
	for _, table := range serviceTables {
		var found bool
		require.NoError(t, conn.QueryRow(context.Background(), `SELECT to_regclass('public.' || $1) IS NOT NULL`, table).Scan(&found))
		assert.False(t, found, table)
	}
	var functions int
	require.NoError(t, conn.QueryRow(context.Background(), `SELECT count(*) FROM pg_proc WHERE proname IN ('claim_rebuild_requests', 'reporting_gauges')`).Scan(&functions))
	assert.Zero(t, functions)
}

func TestMigrationsAreIdempotent(t *testing.T) {
	require.NoError(t, postgres.Migrate(context.Background(), suite.adminDSN, migrations.FS, nopLog{}))
}
