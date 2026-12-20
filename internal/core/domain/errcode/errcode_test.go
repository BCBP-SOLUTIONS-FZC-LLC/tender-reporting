package errcode

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAllListsTheSixteenCodesOfLLD48ByName(t *testing.T) {
	all := All()

	require.Len(t, all, 16)
	for i := 1; i < len(all); i++ {
		assert.Less(t, all[i-1].Name(), all[i].Name())
	}
}

func TestEachCodeHasTheStatusOfLLD48(t *testing.T) {
	want := map[string]int{
		"VALIDATION_FAILED": 400, "INVALID_CURSOR": 400, "IDENTITY_MISSING": 401, "ROLE_INSUFFICIENT": 403,
		"CALLER_NOT_ADMITTED": 403, "TENANT_PATH_MISMATCH": 403, "DENY_TENDER_ACL_INSUFFICIENT": 403,
		"TENDER_NOT_FOUND": 404, "TENANT_NOT_FOUND": 404, "TENANT_DELETED": 409, "READ_MODEL_SEEDING": 503,
		"DEPARTMENTS_UNAVAILABLE": 503, "TENDER_ACL_UNAVAILABLE": 503, "WORKFLOW_ENGINE_UNAVAILABLE": 503,
		"SERVICE_UNAVAILABLE": 503, "INTERNAL_ERROR": 500,
	}
	for name, status := range want {
		c, ok := Lookup(name)
		require.True(t, ok, name)
		assert.Equal(t, status, c.Status(), name)
		assert.Equal(t, status == 503, c.Retryable(), name)
	}
	_, ok := Lookup("NOPE")
	assert.False(t, ok)
}

func TestRegisterRefusesADuplicateCode(t *testing.T) {
	assert.Panics(t, func() { register("INTERNAL_ERROR", 500, false) })
}

func TestErrorCarriesItsCodeDetailAndExtensions(t *testing.T) {
	cause := errors.New("boom")
	e := Wrap(ServiceUnavailable, "database", cause).With("k", 1).WithRetryAfter(30 * time.Second).
		WithFields(FieldError{Field: "from", Message: "bad"})

	assert.Equal(t, "SERVICE_UNAVAILABLE: database: boom", e.Error())
	assert.Equal(t, "VALIDATION_FAILED: x", New(ValidationFailed, "x").Error())
	assert.ErrorIs(t, e, cause)
	assert.Equal(t, map[string]any{"k": 1}, e.Extensions)
	assert.Equal(t, 30*time.Second, e.RetryAfter)
	assert.Len(t, e.Fields, 1)
}

func TestIsComparesCodesAndAsFindsTheError(t *testing.T) {
	e := fmt.Errorf("wrapped: %w", New(TenantNotFound, ""))

	got, ok := As(e)
	require.True(t, ok)
	assert.Equal(t, TenantNotFound, got.Code)
	assert.ErrorIs(t, e, New(TenantNotFound, "other detail"))
	assert.NotErrorIs(t, e, New(TenderNotFound, ""))
	assert.NotErrorIs(t, New(TenantNotFound, ""), errors.New("plain"))
	_, ok = As(errors.New("plain"))
	assert.False(t, ok)
}
