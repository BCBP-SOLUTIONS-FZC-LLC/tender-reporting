package postgres

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestMigrateNamesTheStepThatCouldNotConnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	err := Migrate(ctx, "postgres://tr_migrator@127.0.0.1:1/tender_reporting?sslmode=disable", fstest.MapFS{}, &recLog{})

	assert.ErrorContains(t, err, "inbox migrations", "the first step is the inbox schema, and it names itself")
}
