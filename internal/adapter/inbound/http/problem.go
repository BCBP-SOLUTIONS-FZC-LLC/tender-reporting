// Package http is the inbound HTTP adapter: the router with the platform middleware chains, the probes, the problem
// rendering, the identity middleware and the route table.
package http

import (
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
)

const problemDomain = "tender-reporting"

var problemTypes = buildProblemTypes()

func buildProblemTypes() map[string]problem.Type {
	out := map[string]problem.Type{}
	for _, c := range errcode.All() {
		out[c.Name()] = problem.MustType(problemDomain, typeName(c.Name()), title(c.Name()), c.Status(), c.Name())
	}
	return out
}

func typeName(code string) string {
	return strings.ReplaceAll(strings.ToLower(code), "_", "-")
}

func title(code string) string {
	words := strings.ToLower(strings.ReplaceAll(code, "_", " "))
	return strings.ToUpper(words[:1]) + words[1:]
}

// ProblemType is the RFC 9457 type of an error code (LLD §4.2).
func ProblemType(c errcode.Code) problem.Type { return problemTypes[c.Name()] }

// notImplementedType answers an operation of api/openapi.yaml that is not built yet. It is no code of LLD §4.8: it
// leaves the list of NotBuilt as the stages build the routes.
var notImplementedType = problem.MustType(problemDomain, "not-implemented", "Not implemented", http.StatusNotImplemented, "NOT_IMPLEMENTED")

func toProblem(e *errcode.Error) *problem.Error {
	p := problem.NewError(ProblemType(e.Code), e.Detail)
	p.Err = e
	if e.Code.Status() == http.StatusInternalServerError {
		p.Detail = ""
		return p
	}
	for _, f := range e.Fields {
		p.ValidationErrors = append(p.ValidationErrors, problem.FieldError{Field: f.Field, Message: f.Message})
	}
	if len(e.Extensions) > 0 {
		p.Extensions = make(map[string]any, len(e.Extensions))
		for k, v := range e.Extensions {
			p.Extensions[k] = v
		}
	}
	return p
}

// refusalKey holds the code name of the refusal a request answered.
const refusalKey = "tender_reporting.refusal_code"

// securityEventOf names the security event a refusal code is (LLD §7.4).
var securityEventOf = map[string]string{
	errcode.CallerNotAdmitted.Name():  "caller_not_admitted",
	errcode.TenantPathMismatch.Name(): "tenancy_violation",
}

// AbortWithError answers err as a problem. A coded error keeps its status and code; any other error is the platform's
// internal error.
func AbortWithError(c *gin.Context, err error) {
	e, ok := errcode.As(err)
	if !ok {
		gincommon.AbortWithProblem(c, err)
		return
	}
	c.Set(refusalKey, e.Code.Name())
	status := e.Code.Status()
	if e.RetryAfter > 0 && status == http.StatusServiceUnavailable {
		c.Header("Retry-After", strconv.Itoa(int(math.Ceil(e.RetryAfter.Seconds()))))
	}
	gincommon.AbortWithProblem(c, toProblem(e))
}

// notImplemented answers 501 for an operation that is routed but not built.
func notImplemented(c *gin.Context) {
	gincommon.AbortWithProblem(c, problem.NewError(notImplementedType, "this operation is not built yet"))
}
