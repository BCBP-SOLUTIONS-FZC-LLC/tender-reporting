package http

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/view"
)

// WorkloadService is what the workload route calls (LLD §4.6).
type WorkloadService interface {
	Workload(ctx context.Context, req view.WorkloadRequest) (view.WorkloadPage, error)
}

// workloadRoutes is the workload view's user route, for the reader's own tasks or, with department_id, a department's.
// The reader's right to a department belongs to the service (LLD §2.4 item 7, §4.6).
func workloadRoutes(s Services) Routes {
	h := workloadHandlers{svc: s.Workload}
	return Routes{User: []Route{{Method: http.MethodGet, Path: "/workload", Handlers: []gin.HandlerFunc{h.get}}}}
}

type workloadHandlers struct{ svc WorkloadService }

func (h workloadHandlers) get(c *gin.Context) {
	req, err := view.ParseWorkloadRequest(c.Request.URL.Query())
	if err != nil {
		AbortWithError(c, err)
		return
	}
	out, err := h.svc.Workload(c.Request.Context(), req)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}
