package http

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/view"
)

// ProgressService is what the progress route calls (LLD §4.5).
type ProgressService interface {
	Progress(ctx context.Context, tenderID uuid.UUID) (view.Progress, error)
}

// progressRoutes is the progress view's user route. The reader's standing belongs to the service (LLD §2.4, §4.5).
func progressRoutes(s Services) Routes {
	h := progressHandlers{svc: s.Progress}
	return Routes{User: []Route{{Method: http.MethodGet, Path: "/tenders/:tender_id/progress", Handlers: []gin.HandlerFunc{h.get}}}}
}

type progressHandlers struct{ svc ProgressService }

// get takes no query parameter, as a report refuses one it does not take (LLD §4.4).
func (h progressHandlers) get(c *gin.Context) {
	tenderID, err := uuid.Parse(c.Param("tender_id"))
	if err != nil {
		AbortWithError(c, errcode.New(errcode.ValidationFailed, "A parameter is invalid.").WithFields(errcode.FieldError{Field: "tender_id", Message: "a UUID"}))
		return
	}
	for name := range c.Request.URL.Query() {
		AbortWithError(c, errcode.New(errcode.ValidationFailed, "A parameter is invalid.").WithFields(errcode.FieldError{Field: name, Message: "the progress view takes no parameter"}))
		return
	}
	out, err := h.svc.Progress(c.Request.Context(), tenderID)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}
