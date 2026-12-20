package http

import (
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apispec "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/api"
)

func TestSpecOperationNamesTheOpenAPIOperation(t *testing.T) {
	assert.Equal(t, "GET /api/v1/tenders/{tender_id}/progress", specOp("GET", "/api/v1/tenders/:tender_id/progress"))
	assert.Equal(t, "GET /api/v1/workload", SpecOperation(UserPrefix, Route{Method: "GET", Path: "/workload"}))
	assert.Equal(t, "POST /api/v1/internal/tenants/{tenant_id}/rebuild", SpecOperation(InternalPrefix, Route{Method: "POST", Path: "/tenants/:tenant_id/rebuild"}))
}

func TestJoinPath(t *testing.T) {
	assert.Equal(t, "/a", joinPath("/a", ""))
	assert.Equal(t, "/b", joinPath("", "/b"))
	assert.Equal(t, "/b", joinPath("/", "/b"))
	assert.Equal(t, "/a/b", joinPath("/a/", "/b"))
	assert.Equal(t, "/a/b", joinPath("/a", "/b"))
}

func TestGroupPathOfAnythingButARouterGroupIsTheRelativePath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()

	assert.Equal(t, "/workload", groupPath(r, "/workload"), "an engine is not a RouterGroup")
	assert.Equal(t, "/api/v1/workload", groupPath(r.Group("/api/v1"), "/workload"))
}

func TestJoinPutsRouteListsTogether(t *testing.T) {
	a := Routes{User: []Route{{Path: "/a"}}}
	b := Routes{User: []Route{{Path: "/b"}}, Internal: []Route{{Path: "/c"}}}

	out := Join(a, b)

	assert.Len(t, out.User, 2)
	assert.Len(t, out.Internal, 1)
}

func TestRegisterRefusesARouteOutsideTheSpec(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	chain := func(rt Route) []gin.HandlerFunc { return rt.Handlers }
	ops := map[string]bool{"GET /api/v1/workload": true}

	ok := Route{Method: "GET", Path: "/workload", Handlers: []gin.HandlerFunc{func(*gin.Context) {}}}
	assert.NoError(t, register(r.Group("/api/v1"), ops, []Route{ok}, chain))
	err := register(r.Group("/api/v1"), ops, []Route{{Method: "GET", Path: "/nowhere"}}, chain)
	assert.ErrorContains(t, err, "GET /api/v1/nowhere")
}

func TestEveryOperationIsRouted(t *testing.T) {
	ops, err := apispec.Operations()
	require.NoError(t, err)

	routed := map[string]bool{}
	built := BuiltRoutes(Services{})
	for _, r := range built.User {
		routed[SpecOperation(UserPrefix, r)] = true
	}
	for _, r := range built.Internal {
		routed[SpecOperation(InternalPrefix, r)] = true
	}
	pending := map[string]bool{}
	for _, op := range NotBuilt {
		assert.False(t, pending[op], "%s is listed twice", op)
		pending[op] = true
	}

	for op := range ops {
		assert.True(t, routed[op] != pending[op], "%s must be routed or listed as not built, not both and not neither", op)
	}
	for op := range routed {
		assert.Contains(t, ops, op, "a route outside api/openapi.yaml")
	}
	for op := range pending {
		assert.Contains(t, ops, op, "a not-built entry outside api/openapi.yaml")
	}
	assert.Empty(t, NotBuilt, "every operation of the spec is built")
	assert.Len(t, built.User, 3)
}

func TestEachMeshRouteAdmitsItsOwnCaller(t *testing.T) {
	callers := MeshCallers{TenderDeparture: "tender-app/tender-departure", Operator: "ops/operator"}

	routes := BuiltRoutes(Services{Callers: callers})

	require.Len(t, routes.Internal, 3)
	byOp := map[string][]string{}
	for _, r := range routes.Internal {
		byOp[SpecOperation(InternalPrefix, r)] = r.Callers
	}
	assert.Equal(t, []string{"tender-app/tender-departure"}, byOp["DELETE /api/v1/internal/tenants/{tenant_id}/read-model"])
	assert.Equal(t, []string{"ops/operator"}, byOp["POST /api/v1/internal/tenants/{tenant_id}/rebuild"])
	assert.Equal(t, []string{"ops/operator"}, byOp["GET /api/v1/internal/tenants/{tenant_id}/rebuild"])
}
