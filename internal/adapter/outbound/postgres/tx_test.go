package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

type recMetrics struct {
	port.NopMetrics
	events []string
}

func (m *recMetrics) SecurityEvent(e string) { m.events = append(m.events, e) }

func TestClassifyGivesDatabaseErrorsTheirCatalogueCode(t *testing.T) {
	deadlock := &pgconn.PgError{Code: "40P01"}
	lock := &pgconn.PgError{Code: "55P03"}
	rls := &pgconn.PgError{Code: "42501", Message: "new row violates row-level security policy for table \"rm_tender\""}
	coded := errcode.New(errcode.ValidationFailed, "")
	tests := []struct {
		name string
		err  error
		want *errcode.Code
	}{
		{name: "success", err: nil},
		{name: "deadlock that survived the retries", err: deadlock, want: &errcode.ServiceUnavailable},
		{name: "lock timeout", err: lock, want: &errcode.ServiceUnavailable},
		{name: "statement timeout (LLD §7.3)", err: &pgconn.PgError{Code: "57014"}, want: &errcode.ServiceUnavailable},
		{name: "a row of another tenant (LLD §6.1 item 5)", err: rls, want: &errcode.InternalError},
		{name: "a coded error passes unchanged", err: coded, want: &errcode.ValidationFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &recMetrics{}
			got := (&Transactor{metrics: m}).classify(tt.err)
			if tt.want == nil {
				assert.NoError(t, got)
				return
			}
			e, ok := errcode.As(got)
			require.True(t, ok)
			assert.Equal(t, *tt.want, e.Code)
			assert.Equal(t, tt.want == &errcode.InternalError, len(m.events) == 1, "only a tenancy refusal is a security event")
		})
	}
	plain := errors.New("boom")
	got := (&Transactor{metrics: port.NopMetrics{}}).classify(plain)
	assert.ErrorIs(t, got, plain)
	_, ok := errcode.As(got)
	assert.False(t, ok)
}

func TestTxFromEmptyContext(t *testing.T) {
	_, ok := TxFrom(context.Background())
	assert.False(t, ok)
}

func TestWithTenantSetsTheSettingOnce(t *testing.T) {
	tenant := uuid.New()
	ctx := WithTenant(context.Background(), tenant)
	g, ok := pgcommon.GUCSetFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, tenant.String(), g.TenantID)
	assert.Equal(t, ctx, WithTenant(ctx, tenant), "the same tenant leaves the context as it is")

	other := uuid.New()
	g, _ = pgcommon.GUCSetFromContext(WithTenant(ctx, other))
	assert.Equal(t, other.String(), g.TenantID)
}

func TestTheDeadlockRetryIsFiveAttemptsWaitingTenMillisecondsDoublingToTwoHundredWithJitter(t *testing.T) {
	assert.Equal(t, pgcommon.RetryOptions{
		MaxAttempts: 5, InitialWait: 10 * time.Millisecond, MaxWait: 200 * time.Millisecond, Multiplier: 2, JitterFraction: 0.25,
	}, retry)
}
