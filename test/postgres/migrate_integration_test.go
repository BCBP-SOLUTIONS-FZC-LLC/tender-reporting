//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
)

func TestMigrateNamesTheStepThatFailed(t *testing.T) {
	broken := fstest.MapFS{"000001_broken.up.sql": {Data: []byte("THIS IS NOT SQL;")}, "000001_broken.down.sql": {Data: []byte("SELECT 1;")}}

	err := postgres.Migrate(context.Background(), newDatabase(t), broken, nopLog{})
	assert.ErrorContains(t, err, "service migrations")

	err = postgres.Migrate(context.Background(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1", broken, nopLog{})
	assert.ErrorContains(t, err, "inbox migrations")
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
