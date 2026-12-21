package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
)

func abortEngine(err error) *gin.Engine {
	r := gin.New()
	r.GET("/x", func(c *gin.Context) { AbortWithError(c, err) })
	return r
}

func TestEveryCodeOfLLD48HasAProblemTypeWithItsStatus(t *testing.T) {
	for _, c := range errcode.All() {
		pt := ProblemType(c)

		assert.Equal(t, c.Status(), pt.Status, c.Name())
		assert.Equal(t, c.Name(), pt.Code, c.Name())
	}
}

func TestAProblemTypeHasALowerCaseHyphenatedSlugAndASentenceCaseTitle(t *testing.T) {
	w := send(abortEngine(errcode.New(errcode.TenantPathMismatch, "")), "GET", "/x", nil)

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "Tenant path mismatch", body["title"])
	assert.Equal(t, "TENANT_PATH_MISMATCH", body["errorCode"])
	assert.True(t, strings.HasSuffix(body["type"].(string), "/tenant-path-mismatch"), body["type"])
	assert.Equal(t, "tenant-path-mismatch", typeName("TENANT_PATH_MISMATCH"))
	assert.Equal(t, "Tenant path mismatch", title("TENANT_PATH_MISMATCH"))
}

func TestAnErrorCodeAnswersItsStatusAndErrorCode(t *testing.T) {
	w := send(abortEngine(errcode.New(errcode.TenantNotFound, "gone")), "GET", "/x", nil)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), `"errorCode":"TENANT_NOT_FOUND"`)
	assert.Contains(t, w.Body.String(), "gone")
}

func TestValidationFieldsAndExtensionsAreRendered(t *testing.T) {
	e := errcode.New(errcode.ValidationFailed, "").WithFields(errcode.FieldError{Field: "from", Message: "is after to"}).With("max_days", 3653)

	w := send(abortEngine(e), "GET", "/x", nil)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), `"field":"from"`)
	assert.Contains(t, w.Body.String(), `"max_days":3653`)
}

func TestAnInternalErrorHidesItsDetail(t *testing.T) {
	w := send(abortEngine(errcode.New(errcode.InternalError, "secret detail")), "GET", "/x", nil)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "secret detail")
}

func TestASeedingRefusalCarriesRetryAfter(t *testing.T) {
	cases := []struct {
		name  string
		code  errcode.Code
		delay time.Duration
		want  string
	}{
		{name: "30 seconds", code: errcode.ReadModelSeeding, delay: 30 * time.Second, want: "30"},
		{name: "1.2 seconds rounds up to 2", code: errcode.ReadModelSeeding, delay: 1200 * time.Millisecond, want: "2"},
		{name: "exactly 5 seconds", code: errcode.ReadModelSeeding, delay: 5 * time.Second, want: "5"},
		{name: "no delay sets no header", code: errcode.ReadModelSeeding, delay: 0, want: ""},
		{name: "a non-503 code sets no header", code: errcode.ValidationFailed, delay: 30 * time.Second, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := send(abortEngine(errcode.New(tc.code, "").WithRetryAfter(tc.delay)), "GET", "/x", nil)

			assert.Equal(t, tc.code.Status(), w.Code)
			assert.Equal(t, tc.want, w.Header().Get("Retry-After"))
		})
	}
}

func TestAnErrorWithoutACodeIsLeftToThePlatform(t *testing.T) {
	w := send(abortEngine(errors.New("boom")), "GET", "/x", nil)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}
