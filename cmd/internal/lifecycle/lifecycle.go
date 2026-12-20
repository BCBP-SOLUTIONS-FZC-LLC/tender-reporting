// Package lifecycle runs a workload's servers and background work and stops them in the order LLD §8.1 item 3 sets.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// DrainDelay is how long an API pod answers not ready before it stops accepting (LLD §8.1 item 3).
const DrainDelay = 5 * time.Second

type Server struct {
	Name string
	HTTP *http.Server
}

type Process struct {
	Log        port.Logger
	Servers    []Server
	Background []func(context.Context) error
	Closers    []func(context.Context) error
	Grace      time.Duration
	// DrainDelay overrides DrainDelay; a worker has no traffic to drain and sets zero.
	DrainDelay *time.Duration

	draining atomic.Bool
}

// Draining reports that the termination signal arrived, for the readiness answer.
func (p *Process) Draining() bool { return p.draining.Load() }

// Run starts the servers and the background work and blocks until the stop channel closes or a component fails. On
// stop an API pod fails readiness, waits DrainDelay and drains within Grace; background work (a worker's consumers and
// its rebuild runner) stops claiming first and finishes what it holds (LLD §8.1 item 3).
func (p *Process) Run(stop <-chan struct{}) error {
	bgCtx, cancelBG := context.WithCancel(context.Background())
	defer cancelBG()

	errs := make(chan error, len(p.Servers)+len(p.Background))
	for _, s := range p.Servers {
		go func(s Server) {
			l, err := (&net.ListenConfig{}).Listen(bgCtx, "tcp", s.HTTP.Addr)
			if err != nil {
				errs <- fmt.Errorf("%s server: %w", s.Name, err)
				return
			}
			p.Log.Info("server listening", map[string]any{"server": s.Name, "addr": l.Addr().String()})
			if err := s.HTTP.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errs <- fmt.Errorf("%s server: %w", s.Name, err)
			}
		}(s)
	}
	bgDone := make(chan struct{}, len(p.Background))
	for _, run := range p.Background {
		go func(run func(context.Context) error) {
			defer func() { bgDone <- struct{}{} }()
			if err := run(bgCtx); err != nil && !errors.Is(err, context.Canceled) {
				errs <- err
			}
		}(run)
	}

	var cause error
	select {
	case <-stop:
		p.Log.Info("termination signal received; draining", nil)
	case cause = <-errs:
		p.Log.Error("a workload component failed; stopping", map[string]any{"error": cause.Error()})
	}

	p.draining.Store(true)
	delay := DrainDelay
	if p.DrainDelay != nil {
		delay = *p.DrainDelay
	}
	if cause == nil && delay > 0 {
		time.Sleep(delay)
	}

	cancelBG()
	ctx, cancel := context.WithTimeout(context.Background(), p.Grace)
	defer cancel()
	for _, s := range p.Servers {
		if err := s.HTTP.Shutdown(ctx); err != nil {
			p.Log.Warn("server did not drain in time", map[string]any{"server": s.Name, "error": err.Error()})
		}
	}
wait:
	for range p.Background {
		select {
		case <-bgDone:
		case <-ctx.Done():
			p.Log.Warn("background work still running at the shutdown deadline", nil)
			break wait
		}
	}
	for _, c := range p.Closers {
		if err := c(ctx); err != nil {
			p.Log.Warn("close failed", map[string]any{"error": err.Error()})
		}
	}
	p.Log.Info("stopped", nil)
	return cause
}
