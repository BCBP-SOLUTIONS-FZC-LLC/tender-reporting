package http

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
)

type Route struct {
	Method   string
	Path     string
	Handlers []gin.HandlerFunc
	// Callers are the mesh principals an internal route admits (LLD §6.2).
	Callers []string
}

type Routes struct {
	User     []Route
	Internal []Route
}

type chainFunc func(Route) []gin.HandlerFunc

var ginParam = regexp.MustCompile(`/:([A-Za-z_]+)`)

// specOp maps a gin path to its OpenAPI operation.
func specOp(method, ginPath string) string {
	return method + " " + ginParam.ReplaceAllString(ginPath, "/{$1}")
}

func register(g gin.IRoutes, ops map[string]bool, routes []Route, chain chainFunc) error {
	for _, r := range routes {
		op := specOp(r.Method, groupPath(g, r.Path))
		if !ops[op] {
			return fmt.Errorf("route %s is not an operation of api/openapi.yaml", op)
		}
		g.Handle(r.Method, r.Path, chain(r)...)
	}
	return nil
}

func groupPath(g gin.IRoutes, rel string) string {
	if rg, ok := g.(*gin.RouterGroup); ok {
		return joinPath(rg.BasePath(), rel)
	}
	return rel
}

func joinPath(base, rel string) string {
	switch {
	case rel == "":
		return base
	case base == "" || base == "/":
		return rel
	case base[len(base)-1] == '/' && rel[0] == '/':
		return base + rel[1:]
	default:
		return base + rel
	}
}

// Join puts several route lists together.
func Join(lists ...Routes) Routes {
	var out Routes
	for _, l := range lists {
		out.User = append(out.User, l.User...)
		out.Internal = append(out.Internal, l.Internal...)
	}
	return out
}

// SpecOperation is the OpenAPI operation of a route under a prefix, as "GET /api/v1/workload".
func SpecOperation(prefix string, r Route) string {
	return specOp(r.Method, joinPath(prefix, r.Path))
}

// MeshCallers are the mesh principals of the internal routes (LLD §4.7, §6.2).
type MeshCallers struct {
	TenderDeparture string
	Operator        string
}

// Services are the services the built routes call. A group gets its field here when it is built.
type Services struct {
	Callers MeshCallers
	Tenants TenantService
	Reports ReportService
}

// BuiltRoutes is the route table the server registers. A route group is added here when it is built, and its
// operations leave NotBuilt in the same change.
func BuiltRoutes(s Services) Routes {
	return Join(tenantRoutes(s), analyticsRoutes(s))
}

// NotBuilt lists the operations of api/openapi.yaml that no route serves yet; each answers 501 until built. The list
// only shrinks: the parity test fails for an operation that is neither routed nor listed, and for one that is both.
// Hurl and Schemathesis read it.
var NotBuilt = []string{
	"GET /api/v1/tenders/{tender_id}/progress",
	"GET /api/v1/workload",
}

var specParam = regexp.MustCompile(`/\{([A-Za-z_]+)\}`)

// notBuiltRoutes gives every NotBuilt operation a route that answers 501 behind the user identity chain, so a caller
// meets the refusals of LLD §4.1 before the 501. Only user routes are left; the mesh routes are built.
func notBuiltRoutes() Routes {
	var out Routes
	for _, op := range NotBuilt {
		method, path, _ := strings.Cut(op, " ")
		path = specParam.ReplaceAllString(path, "/:$1")
		out.User = append(out.User, Route{Method: method, Path: strings.TrimPrefix(path, UserPrefix), Handlers: []gin.HandlerFunc{notImplemented}})
	}
	return out
}
