package http

import (
	"context"
	"net/http"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/gin-gonic/gin"
)

type Pinger interface {
	Ping(ctx context.Context) error
}

type PingFunc func(ctx context.Context) error

func (f PingFunc) Ping(ctx context.Context) error { return f(ctx) }

// Dependency is a peer the readiness answer reports and never waits on for its status (LLD §8.1 item 1).
type Dependency struct {
	Name string
	Ping Pinger
}

const readyTimeout = time.Second

// healthz answers the platform's liveness body, and 503 when the workload's own check fails: a worker whose consumer or
// runner has not ticked for 90 seconds is not alive (LLD §8.1 item 1).
func healthz(live func() bool) gin.HandlerFunc {
	platform := gincommon.HealthHandler()
	return func(c *gin.Context) {
		if live != nil && !live() {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "stalled"})
			return
		}
		platform(c)
	}
}

// readyz answers ready while the database answers a SELECT 1 within one second. The dependencies are reported beside
// it and never gate it (LLD §8.1 item 1).
func readyz(db Pinger, info []Dependency, shuttingDown func() bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if shuttingDown != nil && shuttingDown() {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "shutting_down"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), readyTimeout)
		defer cancel()

		// The peers are asked beside the database, so one that hangs takes none of its time.
		peers := make(chan map[string]string, 1)
		go func() { peers <- probeAll(ctx, info) }()
		dbErr := db.Ping(ctx)
		infoResults := <-peers

		body := gin.H{"checks": gin.H{"database": status(dbErr)}, "info": infoResults}
		if dbErr != nil {
			body["status"] = "unavailable"
			c.JSON(http.StatusServiceUnavailable, body)
			return
		}
		body["status"] = "ready"
		c.JSON(http.StatusOK, body)
	}
}

// probeAll asks every peer and gives up at ctx's deadline: a peer that has not answered by then is reported unavailable,
// even when its ping ignores the context, so no peer holds the readiness answer open (LLD §8.1 item 1). The channel is
// buffered, so a late answer is dropped and its goroutine ends.
func probeAll(ctx context.Context, deps []Dependency) map[string]string {
	type answer struct{ name, status string }
	answers := make(chan answer, len(deps))
	for _, d := range deps {
		go func() { answers <- answer{d.Name, status(d.Ping.Ping(ctx))} }()
	}
	out := make(map[string]string, len(deps))
	for len(out) < len(deps) {
		select {
		case a := <-answers:
			out[a.name] = a.status
		case <-ctx.Done():
			for _, d := range deps {
				if _, ok := out[d.Name]; !ok {
					out[d.Name] = "unavailable"
				}
			}
		}
	}
	return out
}

func status(err error) string {
	if err != nil {
		return "unavailable"
	}
	return "ok"
}
