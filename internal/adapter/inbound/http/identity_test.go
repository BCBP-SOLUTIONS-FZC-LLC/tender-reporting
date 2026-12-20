package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
)

const departureXFCC = `By=spiffe://cluster.local/ns/tender-reporting/sa/tender-reporting;URI=spiffe://tender-app/tender-departure`

// seen is the identity the handler behind the middleware read.
func identityEngine(t *testing.T, seen *identity.Identity, mw ...gin.HandlerFunc) *gin.Engine {
	t.Helper()
	r := gin.New()
	chain := append(mw, func(c *gin.Context) {
		*seen = Caller(c)
		c.Status(http.StatusNoContent)
	})
	r.GET("/t/:tenant_id", chain...)
	return r
}

func gatewayHeaders(tenant uuid.UUID) map[string]string {
	return map[string]string{headerTenantID: tenant.String(), headerUserID: uuid.NewString(), headerTenantRoles: "tender_admin,member"}
}

func meshHeaders(tenant uuid.UUID) map[string]string {
	return map[string]string{
		headerTenantID: tenant.String(), headerUserID: "iam-system", headerTenantRoles: "iam-system", headerClientCert: "URI=spiffe://" + "tender-app/tender-departure",
	}
}

func TestUserIdentityReadsTheGatewayHeaders(t *testing.T) {
	var seen identity.Identity
	tenant, dept := uuid.New(), uuid.New()
	h := gatewayHeaders(tenant)
	h[headerDepartments] = dept.String() + ":approver,garbage," + uuid.NewString() + ":boss"
	h[headerCorrelationID] = "corr-1"

	w := send(identityEngine(t, &seen, UserIdentity()), "GET", "/t/"+tenant.String(), h)

	require.Equal(t, http.StatusNoContent, w.Code)
	assert.Equal(t, tenant, seen.TenantID)
	assert.Equal(t, []string{"tender_admin", "member"}, seen.Roles)
	assert.Equal(t, map[uuid.UUID]identity.Level{dept: identity.LevelApprover}, seen.Departments, "a malformed entry is ignored (LLD §4.1 item 1)")
	assert.Equal(t, "corr-1", seen.CorrelationID)
	assert.False(t, seen.System)
}

func TestUserIdentityTakesNoDepartmentsFromAnAbsentHeader(t *testing.T) {
	var seen identity.Identity
	tenant := uuid.New()

	w := send(identityEngine(t, &seen, UserIdentity()), "GET", "/t/"+tenant.String(), gatewayHeaders(tenant))

	assert.Equal(t, http.StatusNoContent, w.Code)
	assert.Empty(t, seen.Departments)
}

func TestUserIdentityRefusesAMissingOrMalformedHeaderWithIdentityMissing(t *testing.T) {
	tenant := uuid.New()
	for _, drop := range []string{headerTenantID, headerUserID, headerTenantRoles} {
		var seen identity.Identity
		h := gatewayHeaders(tenant)
		delete(h, drop)

		w := send(identityEngine(t, &seen, UserIdentity()), "GET", "/t/"+tenant.String(), h)

		assert.Equal(t, http.StatusUnauthorized, w.Code, drop)
		assert.Contains(t, w.Body.String(), `"errorCode":"IDENTITY_MISSING"`, drop)
	}
	for name, value := range map[string]string{headerTenantID: "not-a-uuid", headerUserID: " " + uuid.NewString()} {
		var seen identity.Identity
		h := gatewayHeaders(tenant)
		h[name] = value

		w := send(identityEngine(t, &seen, UserIdentity()), "GET", "/t/"+tenant.String(), h)

		assert.Equal(t, http.StatusUnauthorized, w.Code, name)
	}
}

func TestUserIdentityTakesOnlyTheCanonical36CharacterUUIDForm(t *testing.T) {
	tenant := uuid.New()
	forms := map[string]string{
		"braces":    "{" + tenant.String() + "}",
		"urn":       "urn:uuid:" + tenant.String(),
		"no hyphen": strings.ReplaceAll(tenant.String(), "-", ""),
	}
	for name, value := range forms {
		var seen identity.Identity
		h := gatewayHeaders(tenant)
		h[headerTenantID] = value

		w := send(identityEngine(t, &seen, UserIdentity()), "GET", "/t/"+tenant.String(), h)

		assert.Equal(t, http.StatusUnauthorized, w.Code, name)
		assert.Contains(t, w.Body.String(), `"errorCode":"IDENTITY_MISSING"`, name)
	}

	var seen identity.Identity
	h := gatewayHeaders(tenant)
	h[headerTenantID] = strings.ToUpper(tenant.String())

	w := send(identityEngine(t, &seen, UserIdentity()), "GET", "/t/"+tenant.String(), h)

	assert.Equal(t, http.StatusNoContent, w.Code, "a 36-character UUID is accepted whatever its letter case")
	assert.Equal(t, tenant, seen.TenantID)
}

func TestCallerOfARequestWithNoIdentityIsEmpty(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	assert.Equal(t, identity.Identity{}, Caller(c))
}

func TestUserIdentityTakesAnEmptyRolesHeaderAsNoRoles(t *testing.T) {
	var seen identity.Identity
	tenant := uuid.New()
	h := gatewayHeaders(tenant)
	h[headerTenantRoles] = ""

	w := send(identityEngine(t, &seen, UserIdentity()), "GET", "/t/"+tenant.String(), h)

	assert.Equal(t, http.StatusNoContent, w.Code)
	assert.Empty(t, seen.Roles)
}

func TestUserIdentityRefusesRepeatedAndOversizedHeaders(t *testing.T) {
	tenant := uuid.New()
	var seen identity.Identity

	req := httptest.NewRequest("GET", "/t/"+tenant.String(), nil)
	for k, v := range gatewayHeaders(tenant) {
		req.Header.Set(k, v)
	}
	req.Header.Add(headerTenantID, uuid.NewString())
	w := httptest.NewRecorder()
	identityEngine(t, &seen, UserIdentity()).ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code, "two x-tenant-id values")

	h := gatewayHeaders(tenant)
	h[headerTenantRoles] = strings.Repeat("r,", maxRoles+1)
	assert.Equal(t, http.StatusUnauthorized, send(identityEngine(t, &seen, UserIdentity()), "GET", "/t/"+tenant.String(), h).Code)

	h = gatewayHeaders(tenant)
	h[headerDepartments] = strings.Repeat("d,", maxDepartments+1)
	assert.Equal(t, http.StatusUnauthorized, send(identityEngine(t, &seen, UserIdentity()), "GET", "/t/"+tenant.String(), h).Code)
}

func TestSystemIdentityAdmitsTheListedCallerAndMarksTheIdentitySystem(t *testing.T) {
	var seen identity.Identity
	tenant := uuid.New()
	r := identityEngine(t, &seen, SystemIdentity("tender-app/tender-departure"), PathTenant("tenant_id", nil))

	w := send(r, "GET", "/t/"+tenant.String(), meshHeaders(tenant))

	require.Equal(t, http.StatusNoContent, w.Code)
	assert.True(t, seen.System)
	assert.Equal(t, tenant, seen.TenantID)
}

func TestSystemIdentityRefusesAnotherCallerWith403CallerNotAdmitted(t *testing.T) {
	var seen identity.Identity
	tenant := uuid.New()
	r := identityEngine(t, &seen, SystemIdentity("ops/operator"))

	for _, xfcc := range []string{departureXFCC, "", "Hash=abc", `URI=""`} {
		h := meshHeaders(tenant)
		h[headerClientCert] = xfcc

		w := send(r, "GET", "/t/"+tenant.String(), h)

		assert.Equal(t, http.StatusForbidden, w.Code, xfcc)
		assert.Contains(t, w.Body.String(), `"errorCode":"CALLER_NOT_ADMITTED"`, xfcc)
	}
}

func TestSystemIdentityRefusesARequestWithoutTheSystemUserWith403RoleInsufficient(t *testing.T) {
	tenant := uuid.New()
	for name, mutate := range map[string]func(map[string]string){
		"user":  func(h map[string]string) { h[headerUserID] = uuid.NewString() },
		"roles": func(h map[string]string) { h[headerTenantRoles] = "tender_admin" },
	} {
		var seen identity.Identity
		h := meshHeaders(tenant)
		mutate(h)

		w := send(identityEngine(t, &seen, SystemIdentity("tender-app/tender-departure")), "GET", "/t/"+tenant.String(), h)

		assert.Equal(t, http.StatusForbidden, w.Code, name)
		assert.Contains(t, w.Body.String(), `"errorCode":"ROLE_INSUFFICIENT"`, name)
	}
}

func TestSystemIdentityRefusesMissingHeadersWith401(t *testing.T) {
	tenant := uuid.New()
	for _, drop := range []string{headerTenantID, headerUserID, headerTenantRoles} {
		var seen identity.Identity
		h := meshHeaders(tenant)
		delete(h, drop)

		w := send(identityEngine(t, &seen, SystemIdentity("tender-app/tender-departure")), "GET", "/t/"+tenant.String(), h)

		assert.Equal(t, http.StatusUnauthorized, w.Code, drop)
	}
}

func TestPathTenantRefusesADifferentOrMalformedPathTenantWith403(t *testing.T) {
	var seen identity.Identity
	tenant := uuid.New()
	log := &recordingLog{}
	r := identityEngine(t, &seen, SystemIdentity("tender-app/tender-departure"), PathTenant("tenant_id", log))

	for _, path := range []string{uuid.NewString(), "not-a-uuid"} {
		w := send(r, "GET", "/t/"+path, meshHeaders(tenant))

		assert.Equal(t, http.StatusForbidden, w.Code, path)
		assert.Contains(t, w.Body.String(), `"errorCode":"TENANT_PATH_MISMATCH"`, path)
	}
	assert.Len(t, log.warns, 2, "the security event is logged and stays out of the answer")
	assert.NotContains(t, send(r, "GET", "/t/"+uuid.NewString(), meshHeaders(tenant)).Body.String(), tenant.String())
}

func TestPathTenantWithoutAnIdentityIsRefused(t *testing.T) {
	r := gin.New()
	r.GET("/t/:tenant_id", PathTenant("tenant_id", nil), func(c *gin.Context) { c.Status(http.StatusNoContent) })

	assert.Equal(t, http.StatusForbidden, send(r, "GET", "/t/"+uuid.NewString(), nil).Code)
}

func TestCallerAdmittedReadsTheNearestHopOnly(t *testing.T) {
	admitted := []string{"tender-app/tender-departure"}

	assert.True(t, callerAdmitted(`URI=spiffe://other/x, By=a;URI="spiffe://tender-app/tender-departure"`, admitted))
	assert.False(t, callerAdmitted(`URI=spiffe://tender-app/tender-departure, URI=spiffe://other/x`, admitted), "an earlier hop is not the caller")
	assert.True(t, callerAdmitted(`Subject="CN=a,O=b";URI=spiffe://tender-app/tender-departure`, admitted), "a quoted value may hold , ; =")
	assert.False(t, callerAdmitted(`Subject="CN=a\"`+`;URI=spiffe://tender-app/tender-departure"`, admitted))
}

type recordingLog struct{ warns []string }

func (l *recordingLog) Debug(string, map[string]any) {}
func (l *recordingLog) Info(string, map[string]any)  {}
func (l *recordingLog) Warn(m string, _ map[string]any) {
	l.warns = append(l.warns, m)
}
func (l *recordingLog) Error(string, map[string]any) {}
