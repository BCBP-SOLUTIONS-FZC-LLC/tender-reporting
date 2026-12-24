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
	cases := []struct {
		name   string
		mutate func(h map[string]string)
		repeat string // a header sent a second time
		want   int
	}{
		{name: "two x-tenant-id values", repeat: headerTenantID, want: http.StatusUnauthorized},
		{name: "two x-user-id values", repeat: headerUserID, want: http.StatusUnauthorized},
		{name: "two x-tenant-roles values", repeat: headerTenantRoles, want: http.StatusUnauthorized},
		{name: "two x-departments values", mutate: func(h map[string]string) { h[headerDepartments] = uuid.NewString() }, repeat: headerDepartments, want: http.StatusUnauthorized},
		{name: "roles of 4096 bytes", mutate: func(h map[string]string) { h[headerTenantRoles] = strings.Repeat("r", maxRolesBytes) }, want: http.StatusNoContent},
		{name: "roles of 4097 bytes", mutate: func(h map[string]string) { h[headerTenantRoles] = strings.Repeat("r", maxRolesBytes+1) }, want: http.StatusUnauthorized},
		{name: "roles with 63 commas", mutate: func(h map[string]string) { h[headerTenantRoles] = strings.Repeat("r,", maxRoles-1) + "r" }, want: http.StatusNoContent},
		{name: "roles with 64 commas", mutate: func(h map[string]string) { h[headerTenantRoles] = strings.Repeat("r,", maxRoles) + "r" }, want: http.StatusUnauthorized},
		{name: "departments of 16384 bytes", mutate: func(h map[string]string) { h[headerDepartments] = strings.Repeat("d", maxDepartmentBytes) }, want: http.StatusNoContent},
		{name: "departments of 16385 bytes", mutate: func(h map[string]string) { h[headerDepartments] = strings.Repeat("d", maxDepartmentBytes+1) }, want: http.StatusUnauthorized},
		{name: "departments with 199 commas", mutate: func(h map[string]string) { h[headerDepartments] = strings.Repeat("d,", maxDepartments-1) + "d" }, want: http.StatusNoContent},
		{name: "departments with 200 commas", mutate: func(h map[string]string) { h[headerDepartments] = strings.Repeat("d,", maxDepartments) + "d" }, want: http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen identity.Identity
			req := httptest.NewRequest("GET", "/t/"+tenant.String(), nil)
			h := gatewayHeaders(tenant)
			if tc.mutate != nil {
				tc.mutate(h)
			}
			for k, v := range h {
				req.Header.Set(k, v)
			}
			if tc.repeat != "" {
				req.Header.Add(tc.repeat, h[tc.repeat])
			}
			w := httptest.NewRecorder()

			identityEngine(t, &seen, UserIdentity()).ServeHTTP(w, req)

			assert.Equal(t, tc.want, w.Code)
			if tc.want == http.StatusUnauthorized {
				assert.Contains(t, w.Body.String(), `"errorCode":"IDENTITY_MISSING"`)
			}
		})
	}
}

func TestSystemIdentityAdmitsTheListedCallerAndMarksTheIdentitySystem(t *testing.T) {
	var seen identity.Identity
	tenant := uuid.New()
	log := &recordingLog{}
	r := identityEngine(t, &seen, SystemIdentity("tender-app/tender-departure"), PathTenant("tenant_id", log))

	w := send(r, "GET", "/t/"+tenant.String(), meshHeaders(tenant))

	require.Equal(t, http.StatusNoContent, w.Code)
	assert.True(t, seen.System)
	assert.Equal(t, tenant, seen.TenantID)
	assert.Empty(t, log.warns, "a matching path tenant logs nothing")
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
	cases := []struct {
		name   string
		mutate func(h map[string]string)
		repeat string
	}{
		{name: "no x-tenant-id", mutate: func(h map[string]string) { delete(h, headerTenantID) }},
		{name: "invalid x-tenant-id", mutate: func(h map[string]string) { h[headerTenantID] = "not-a-uuid" }},
		{name: "no x-user-id", mutate: func(h map[string]string) { delete(h, headerUserID) }},
		{name: "no x-tenant-roles", mutate: func(h map[string]string) { delete(h, headerTenantRoles) }},
		{name: "two x-user-id values", repeat: headerUserID},
		{name: "two x-tenant-roles values", repeat: headerTenantRoles},
		{name: "two x-tenant-id values", repeat: headerTenantID},
		{name: "two x-departments values", mutate: func(h map[string]string) { h[headerDepartments] = uuid.NewString() }, repeat: headerDepartments},
		{name: "roles over 4096 bytes", mutate: func(h map[string]string) { h[headerTenantRoles] = strings.Repeat("r", maxRolesBytes+1) }},
		{name: "roles with 64 commas", mutate: func(h map[string]string) { h[headerTenantRoles] = strings.Repeat("r,", maxRoles) + "r" }},
		{name: "departments over 16 KiB", mutate: func(h map[string]string) { h[headerDepartments] = strings.Repeat("d", maxDepartmentBytes+1) }},
		{name: "departments with 200 commas", mutate: func(h map[string]string) { h[headerDepartments] = strings.Repeat("d,", maxDepartments) + "d" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen identity.Identity
			h := meshHeaders(tenant)
			if tc.mutate != nil {
				tc.mutate(h)
			}
			req := httptest.NewRequest("GET", "/t/"+tenant.String(), nil)
			for k, v := range h {
				req.Header.Set(k, v)
			}
			if tc.repeat != "" {
				req.Header.Add(tc.repeat, h[tc.repeat])
			}
			w := httptest.NewRecorder()

			identityEngine(t, &seen, SystemIdentity("tender-app/tender-departure")).ServeHTTP(w, req)

			assert.Equal(t, http.StatusUnauthorized, w.Code)
			assert.Contains(t, w.Body.String(), `"errorCode":"IDENTITY_MISSING"`)
		})
	}
}

func TestSystemIdentityChecksTheHeadersBeforeTheCaller(t *testing.T) {
	var seen identity.Identity
	tenant := uuid.New()
	h := meshHeaders(tenant)
	h[headerClientCert] = "URI=spiffe://ops/operator"
	delete(h, headerTenantRoles)

	w := send(identityEngine(t, &seen, SystemIdentity("tender-app/tender-departure")), "GET", "/t/"+tenant.String(), h)

	assert.Equal(t, http.StatusUnauthorized, w.Code, "an unadmitted caller with missing headers gets 401, not 403")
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
	assert.True(t, callerAdmitted(`By=a;uri=spiffe://tender-app/tender-departure`, admitted), "the URI key is matched whatever its case")
	assert.False(t, callerAdmitted(`Subject="CN=a\"`+`;URI=spiffe://tender-app/tender-departure"`, admitted))
}

type recordingLog struct{ warns []string }

func (l *recordingLog) Debug(string, map[string]any) {}
func (l *recordingLog) Info(string, map[string]any)  {}
func (l *recordingLog) Warn(m string, _ map[string]any) {
	l.warns = append(l.warns, m)
}
func (l *recordingLog) Error(string, map[string]any) {}
