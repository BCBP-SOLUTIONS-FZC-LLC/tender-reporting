package http

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/report"
)

// ReportService is what the analytics route calls (LLD §4.4).
type ReportService interface {
	Report(ctx context.Context, req report.Request) (any, error)
}

// analyticsRoutes is the one user route of the six reports. The role check and the tenant gate belong to the service
// (LLD §4.3, §4.4).
func analyticsRoutes(s Services) Routes {
	h := analyticsHandlers{svc: s.Reports}
	return Routes{User: []Route{{Method: http.MethodGet, Path: "/analytics/:report", Handlers: []gin.HandlerFunc{h.get}}}}
}

type analyticsHandlers struct{ svc ReportService }

func (h analyticsHandlers) get(c *gin.Context) {
	req, err := report.ParseRequest(c.Param("report"), c.Request.URL.Query())
	if err != nil {
		AbortWithError(c, err)
		return
	}
	out, err := h.svc.Report(c.Request.Context(), req)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}
