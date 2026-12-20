//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
)

func TestRowLevelSecurityIsForcedOnEveryTableButTheInbox(t *testing.T) {
	for _, table := range append([]string{"processed_events"}, serviceTables...) {
		var enabled, forced bool
		require.NoError(t, admin(t).QueryRow(context.Background(),
			`SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = $1 AND relkind = 'r'`, table).Scan(&enabled, &forced))
		want := table != "processed_events"
		assert.Equal(t, want, enabled, table+" enabled")
		assert.Equal(t, want, forced, table+" forced")
	}
}

func TestATenantSeesOnlyItsOwnRowsInEveryTable(t *testing.T) {
	a, b := newID(), newID()
	seed(t, a)
	seed(t, b)

	for _, role := range []string{postgres.RoleApp, postgres.RoleWorker} {
		tx := begin(t, role, a)
		for _, in := range tenantTables() {
			assert.Equal(t, 1, count(t, tx, `SELECT count(*) FROM `+in.table), "%s reads %s as tenant A", role, in.table)
			assert.Equal(t, 0, count(t, tx, `SELECT count(*) FROM `+in.table+` WHERE tenant_id = $1`, b), "%s reads %s of tenant B", role, in.table)
		}
	}
}

func TestWithoutATenantSettingNoRowIsVisible(t *testing.T) {
	seed(t, newID())

	tx := begin(t, postgres.RoleWorker, uuid.Nil)

	for _, in := range tenantTables() {
		assert.Equal(t, 0, count(t, tx, `SELECT count(*) FROM `+in.table), in.table)
	}
}

func TestAnotherTenantsRowsCannotBeWrittenUpdatedOrDeleted(t *testing.T) {
	a, b := newID(), newID()
	seed(t, b)

	for _, in := range tenantTables() {
		tx := begin(t, postgres.RoleWorker, a)
		err := tryExec(tx, in.insert, b)
		assert.Equal(t, "42501", sqlState(err), "insert of tenant B's row into %s as tenant A", in.table)
	}
	tx := begin(t, postgres.RoleWorker, a)
	for _, in := range tenantTables() {
		tag, err := tx.Exec(context.Background(), `DELETE FROM `+in.table+` WHERE tenant_id = $1`, b)
		require.NoError(t, err)
		assert.Zero(t, tag.RowsAffected(), "delete from %s", in.table)
	}
	tag, err := tx.Exec(context.Background(), `UPDATE tenant_state SET last_applied_at = now() WHERE tenant_id = $1`, b)
	require.NoError(t, err)
	assert.Zero(t, tag.RowsAffected())

	check := begin(t, postgres.RoleWorker, b)
	for _, in := range tenantTables() {
		assert.Equal(t, 1, count(t, check, `SELECT count(*) FROM `+in.table), in.table+" of tenant B survives")
	}
}

func TestTheAPIRoleCannotWriteTheReadModelButTheDeletionRoleCanDelete(t *testing.T) {
	tenant := newID()
	seed(t, tenant)

	tx := begin(t, postgres.RoleApp, tenant)
	assert.Equal(t, "42501", sqlState(tryExec(tx, `DELETE FROM rm_tender`)), "tr_app has no DELETE on the read model")

	del := begin(t, postgres.RoleApp, tenant)
	exec(t, del, `SET LOCAL ROLE `+postgres.RoleDeletion)
	for _, table := range serviceTables[1:] {
		exec(t, del, `DELETE FROM `+table)
		assert.Equal(t, 0, count(t, del, `SELECT count(*) FROM `+table), table)
	}
	assert.Equal(t, 1, count(t, del, `SELECT count(*) FROM tenant_state`), "the deletion role keeps the state row to mark it deleted")
	require.NoError(t, del.Commit(context.Background()))
}
