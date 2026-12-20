package http

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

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
	w := send(abortEngine(errcode.New(errcode.ReadModelSeeding, "").WithRetryAfter(30*time.Second)), "GET", "/x", nil)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Equal(t, "30", w.Header().Get("Retry-After"))
}

func TestAnErrorWithoutACodeIsLeftToThePlatform(t *testing.T) {
	w := send(abortEngine(errors.New("boom")), "GET", "/x", nil)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestNotImplementedAnswers501(t *testing.T) {
	r := gin.New()
	r.GET("/x", notImplemented)

	w := send(r, "GET", "/x", nil)

	assert.Equal(t, http.StatusNotImplemented, w.Code)
	assert.Contains(t, w.Body.String(), `"errorCode":"NOT_IMPLEMENTED"`)
}
