package peer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTheDependencyNamesAreThoseOfTheMetricsLabels(t *testing.T) {
	assert.Equal(t, []string{"tender-service", "workflow-engine", "tender-acl", "catalog"},
		[]string{TenderService, WorkflowEngine, TenderACL, Catalog}, "LLD §7.4 item 2")
}

func TestProbeAsksHealthzAndAcceptsA2xx(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { path = r.URL.Path }))
	defer srv.Close()

	err := Probe(srv.Client(), srv.URL+"/")(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "/healthz", path)
}

func TestProbeReportsAnErrorStatusAndATransportError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer srv.Close()

	assert.ErrorContains(t, Probe(srv.Client(), srv.URL)(context.Background()), "status 503")
	assert.ErrorContains(t, Probe(http.DefaultClient, "http://127.0.0.1:1")(context.Background()), "probe")
	assert.ErrorContains(t, Probe(http.DefaultClient, "http://bad host")(context.Background()), "probe")
}

func TestProbeNamesItsURLAndWrapsTheErrorOfACancelledOrExpiredContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	cases := []struct {
		name string
		ctx  context.Context
		want error
	}{
		{name: "cancelled", ctx: cancelled, want: context.Canceled},
		{name: "past its deadline", ctx: expired, want: context.DeadlineExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Probe(srv.Client(), srv.URL)(tc.ctx)

			require.ErrorIs(t, err, tc.want)
			assert.ErrorContains(t, err, "probe "+srv.URL+"/healthz")
		})
	}

	err := Probe(http.DefaultClient, "http://127.0.0.1:1")(context.Background())

	require.Error(t, err)
	assert.ErrorContains(t, err, "probe http://127.0.0.1:1/healthz")
	var netErr *url.Error
	assert.ErrorAs(t, err, &netErr, "the transport error is wrapped")
}
