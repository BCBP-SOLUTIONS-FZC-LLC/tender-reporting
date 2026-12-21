package catalog

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

var (
	tenant    = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")
	other     = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f2")
	bd        = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000d1")
	contracts = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000d2")
	start     = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
)

// clock is a settable clock, so a cache's age is set and never waited for.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type counter struct {
	port.NopMetrics
	missing []string
}

func (c *counter) CatalogCodeMissing(code string) { c.missing = append(c.missing, code) }

// fake answers the departments read with whatever status and body it is set to, and counts the reads.
type fake struct {
	mu     sync.Mutex
	status int
	body   string
	calls  atomic.Int32
	tenant atomic.Value
	path   atomic.Value
}

func (f *fake) set(status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.body = status, body
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	f.tenant.Store(r.Header.Get("x-tenant-id"))
	f.path.Store(r.URL.Path)
	f.mu.Lock()
	status, body := f.status, f.body
	f.mu.Unlock()
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

const both = `{"departments":[{"id":"` + "0198c0a2-0000-7000-8000-0000000000d1" + `","code":"TENDER_BD"},{"id":"` + "0198c0a2-0000-7000-8000-0000000000d2" + `","code":"CONTRACTS"},{"id":"0198c0a2-0000-7000-8000-0000000000d3","code":"HR"}]}`

func rig(t *testing.T) (*Departments, *fake, *clock, *counter) {
	t.Helper()
	f := &fake{status: http.StatusOK, body: both}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	clk := &clock{now: start}
	m := &counter{}
	return New(peer.New("catalog", srv.URL, nil), 10*time.Second, clk, m), f, clk, m
}

func TestSystemDepartmentsReadsTheCatalogAsTheSystemCallerAndResolvesBothCodes(t *testing.T) {
	d, f, _, m := rig(t)

	got, err := d.SystemDepartments(t.Context(), tenant)

	require.NoError(t, err)
	assert.Equal(t, port.SystemDepartments{TenderBD: bd, Contracts: contracts}, got)
	assert.Equal(t, "/api/v1/internal/departments", f.path.Load())
	assert.Equal(t, tenant.String(), f.tenant.Load())
	assert.Empty(t, m.missing)
}

func TestAMissingCodeIsCountedAndResolvesToNothing(t *testing.T) {
	d, f, _, m := rig(t)
	f.set(200, `{"departments":[{"id":"0198c0a2-0000-7000-8000-0000000000d1","code":"TENDER_BD"}]}`)

	got, err := d.SystemDepartments(t.Context(), tenant)

	require.NoError(t, err)
	assert.Equal(t, port.SystemDepartments{TenderBD: bd}, got)
	assert.Equal(t, []string{"CONTRACTS"}, m.missing)
}

func TestAnAnswerIsServedFromTheCacheFor600SecondsPerTenant(t *testing.T) {
	d, f, clk, _ := rig(t)
	_, err := d.SystemDepartments(t.Context(), tenant)
	require.NoError(t, err)

	clk.advance(freshFor - time.Second)
	_, err = d.SystemDepartments(t.Context(), tenant)
	require.NoError(t, err)
	assert.Equal(t, int32(1), f.calls.Load(), "a fresh answer is not read again")

	_, err = d.SystemDepartments(t.Context(), other)
	require.NoError(t, err)
	assert.Equal(t, int32(2), f.calls.Load(), "another tenant has its own entry")

	clk.advance(2 * time.Second)
	_, err = d.SystemDepartments(t.Context(), tenant)
	require.NoError(t, err)
	assert.Equal(t, int32(3), f.calls.Load(), "an answer past 600 seconds is read again")
}

func TestAStaleAnswerCoversACatalogThatIsDownForUpToADay(t *testing.T) {
	d, f, clk, _ := rig(t)
	_, err := d.SystemDepartments(t.Context(), tenant)
	require.NoError(t, err)
	f.set(http.StatusBadGateway, "")

	clk.advance(freshFor + time.Second)
	got, err := d.SystemDepartments(t.Context(), tenant)
	require.NoError(t, err)
	assert.Equal(t, contracts, got.Contracts)

	clk.advance(staleFor)
	_, err = d.SystemDepartments(t.Context(), tenant)
	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.DepartmentsUnavailable, e.Code)
}

func TestAStaleAnswerIsServedUpToADayPastItsExpiry(t *testing.T) {
	d, f, clk, _ := rig(t)
	_, err := d.SystemDepartments(t.Context(), tenant)
	require.NoError(t, err)
	f.set(http.StatusBadGateway, "")

	clk.advance(freshFor + staleFor - time.Second)
	got, err := d.SystemDepartments(t.Context(), tenant)
	require.NoError(t, err)
	assert.Equal(t, contracts, got.Contracts)

	clk.advance(2 * time.Second)
	_, err = d.SystemDepartments(t.Context(), tenant)
	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.DepartmentsUnavailable, e.Code)
}

func TestWithNothingCachedAServerErrorOrNoAnswerIsUnavailable(t *testing.T) {
	d, f, _, _ := rig(t)
	f.set(http.StatusServiceUnavailable, "")
	_, err := d.SystemDepartments(t.Context(), tenant)
	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.DepartmentsUnavailable, e.Code)

	down := New(peer.New("catalog", "http://127.0.0.1:1", nil), time.Second, &clock{now: start}, port.NopMetrics{})
	_, err = down.SystemDepartments(t.Context(), tenant)
	e, ok = errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.DepartmentsUnavailable, e.Code)
}

func TestAnyOtherRefusalIsAnInternalFaultEvenWithAStaleAnswerCached(t *testing.T) {
	d, f, clk, _ := rig(t)
	f.set(http.StatusForbidden, "")
	_, err := d.SystemDepartments(t.Context(), tenant)
	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.InternalError, e.Code)

	f.set(200, both)
	_, err = d.SystemDepartments(t.Context(), tenant)
	require.NoError(t, err)
	clk.advance(freshFor + time.Second)
	f.set(http.StatusUnauthorized, "")
	_, err = d.SystemDepartments(t.Context(), tenant)
	e, ok = errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.InternalError, e.Code)
}

func TestAnUndecodableAnswerIsAnInternalFault(t *testing.T) {
	d, f, _, _ := rig(t)
	f.set(200, "not json")

	_, err := d.SystemDepartments(t.Context(), tenant)

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.InternalError, e.Code)
}
