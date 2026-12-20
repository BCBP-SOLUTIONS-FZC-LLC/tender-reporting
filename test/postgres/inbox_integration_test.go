//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	rmstore "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
)

func TestInboxRollsBackTheClaimAndTheWritesWhenTheFunctionFails(t *testing.T) {
	r := newIngestRig(t)
	pool, err := openPool(t, postgres.RoleWorker, postgres.PoolSpec{Name: "worker", Role: postgres.RoleWorker, TenantScoped: true}, testDatabase)
	require.NoError(t, err)
	inbox, err := postgres.NewInbox(pool, "tender_reporting")
	require.NoError(t, err)
	store := rmstore.New(pool)
	env := events.Envelope[json.RawMessage]{ID: newID().String(), Type: "x", TenantID: r.tenant.String(), Timestamp: t0}
	boom := errors.New("handler failed")
	tender := newID()

	err = inbox.Process(context.Background(), "tender_reporting", env, func(ctx context.Context) error {
		require.NoError(t, store.Apply(ctx, r.tenant, 1, readmodel.TenderRestricted{TenderID: tender}))
		return boom
	})

	require.ErrorIs(t, err, boom, "the function's error reaches the caller, which the dispatcher matches")
	assert.Equal(t, 0, r.inboxRows(env.ID), "the claim rolled back")
	assert.Equal(t, 0, r.tenderRows(1), "the write rolled back")

	require.NoError(t, inbox.Process(context.Background(), "tender_reporting", env, func(context.Context) error { return nil }))
	assert.Equal(t, 1, r.inboxRows(env.ID), "a redelivery claims it")
}
