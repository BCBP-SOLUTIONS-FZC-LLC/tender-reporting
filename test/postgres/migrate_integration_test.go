//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
)

func TestMigrateNamesTheStepThatFailed(t *testing.T) {
	broken := fstest.MapFS{"000001_broken.up.sql": {Data: []byte("THIS IS NOT SQL;")}, "000001_broken.down.sql": {Data: []byte("SELECT 1;")}}

	err := postgres.Migrate(context.Background(), newDatabase(t), broken, nopLog{})
	assert.ErrorContains(t, err, "service migrations")

	err = postgres.Migrate(context.Background(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1", broken, nopLog{})
	assert.ErrorContains(t, err, "inbox migrations")
}
