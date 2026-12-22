//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/db/migrations"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
)

func TestMigrateNamesTheStepThatFailed(t *testing.T) {
	broken := fstest.MapFS{"000001_broken.up.sql": {Data: []byte("THIS IS NOT SQL;")}, "000001_broken.down.sql": {Data: []byte("SELECT 1;")}}

	err := postgres.Migrate(context.Background(), newDatabase(t), broken, nopLog{})
	assert.ErrorContains(t, err, "service migrations")

	err = postgres.Migrate(context.Background(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1", broken, nopLog{})
	assert.ErrorContains(t, err, "inbox migrations")
}

// migratorDatabase makes a database set up as the platform does it (LLD §6.1): btree_gin is there, and the role that
// migrates is no superuser, owns the schema and is a member of tr_system. It answers that role's DSN. The roles of the
// service are cluster-wide and already there.
func migratorDatabase(t *testing.T) string {
	t.Helper()
	role := "mig_" + strings.ReplaceAll(newID().String(), "-", "")
	run := func(conn *pgx.Conn, sql string) {
		_, err := conn.Exec(context.Background(), sql)
		require.NoError(t, err, sql)
	}
	run(admin(t), fmt.Sprintf(`CREATE ROLE %s NOSUPERUSER NOBYPASSRLS LOGIN PASSWORD '%s'`, role, rolePassword))
	// Registered before the database, so the role is dropped after the database that holds its objects.
	t.Cleanup(func() { _, _ = admin(t).Exec(context.Background(), `DROP ROLE IF EXISTS `+role) })
	run(admin(t), `GRANT tr_system TO `+role)

	dsn := newDatabase(t)
	setup, err := pgx.Connect(context.Background(), dsn)
	require.NoError(t, err)
	defer func() { require.NoError(t, setup.Close(context.Background())) }()
	run(setup, `CREATE EXTENSION btree_gin`)
	run(setup, `ALTER SCHEMA public OWNER TO `+role)

	u, err := url.Parse(dsn)
	require.NoError(t, err)
	u.User = url.UserPassword(role, rolePassword)
	return u.String()
}

func TestMigrateAsTheMigrationRoleThatIsNoSuperuser(t *testing.T) {
	dsn := migratorDatabase(t)

	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))

	conn, err := pgx.Connect(context.Background(), dsn)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close(context.Background())) }()
	var owned int
	require.NoError(t, conn.QueryRow(context.Background(), `SELECT count(*) FROM pg_proc WHERE proname IN
		('claim_rebuild_requests', 'reporting_gauges') AND proowner = 'tr_system'::regrole
		AND has_function_privilege('tr_worker', oid, 'EXECUTE') AND NOT has_function_privilege('tr_app', oid, 'EXECUTE')`).Scan(&owned))
	assert.Equal(t, 2, owned)
	var creates bool
	require.NoError(t, conn.QueryRow(context.Background(), `SELECT has_schema_privilege('tr_system', 'public', 'CREATE')`).Scan(&creates))
	assert.False(t, creates, "tr_system holds CREATE on the schema only while the functions are handed to it")
}

func TestMigrateAppliesTheInboxMigrationBeforeTheServicesWithALockTimeoutOfFiveSeconds(t *testing.T) {
	// The service's migration reads the inbox table and checks the session's lock_timeout, so it fails unless the inbox
	// migration ran first and the Job's 5 s lock timeout is in force (LLD §8.1 item 4).
	ordered := fstest.MapFS{
		"000001_order.up.sql": {Data: []byte(`SELECT 1 FROM processed_events LIMIT 0;
DO $$ BEGIN
	IF current_setting('lock_timeout') <> '5s' THEN RAISE EXCEPTION 'lock_timeout is %', current_setting('lock_timeout'); END IF;
END $$;`)},
		"000001_order.down.sql": {Data: []byte("SELECT 1;")},
	}

	err := postgres.Migrate(context.Background(), newDatabase(t), ordered, nopLog{})

	require.NoError(t, err)
	assert.Equal(t, 5*time.Second, postgres.MigrationLockTimeout)
}
