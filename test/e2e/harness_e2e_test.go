//go:build e2e

package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	binaryDeadline = 3 * time.Minute
	readyDeadline  = time.Minute
	stopDeadline   = 30 * time.Second
	pollEvery      = 200 * time.Millisecond
)

// writeSecrets writes the secret files the binaries name through *_FILE variables, one login per pool, over a direct
// connection to PostgreSQL.
func writeSecrets() error {
	e2eSuite.secrets = filepath.Join(e2eSuite.dir, "secrets")
	if err := os.MkdirAll(e2eSuite.secrets, 0o700); err != nil {
		return err
	}
	dsn := func(role string) string {
		return fmt.Sprintf("postgres://%s:%s@%s:%s/tender_reporting?sslmode=disable", role, rolePasswd, e2eSuite.pgHost, e2eSuite.pgPort)
	}
	files := map[string]string{
		"database_url":           dsn("tr_app"),
		"worker_database_url":    dsn("tr_worker"),
		"migration_database_url": e2eSuite.adminDSN,
	}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(e2eSuite.secrets, name), []byte(value), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// baseEnv is the environment every binary starts with. A test overrides what it needs and adds the ports.
func baseEnv() map[string]string {
	secret := func(name string) string { return filepath.Join(e2eSuite.secrets, name) }
	return map[string]string{
		"APP_ENV":                     "local",
		"LOG_LEVEL":                   "info",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://127.0.0.1:1",
		"OTEL_TRACES_SAMPLER_ARG":     "0",
		"DATABASE_URL_FILE":           secret("database_url"),
		"WORKER_DATABASE_URL_FILE":    secret("worker_database_url"),
		"MIGRATION_DATABASE_URL_FILE": secret("migration_database_url"),
		"PG_BOUNCER_MODE":             "false",
		"AWS_REGION":                  "ap-south-1",
		"AWS_ACCESS_KEY_ID":           "test",
		"AWS_SECRET_ACCESS_KEY":       "test",
		"TENDER_QUEUE_URL":            "http://127.0.0.1:1/000000000000/tender-reporting-q",
		"ENGINE_QUEUE_URL":            "http://127.0.0.1:1/000000000000/wf-workflow-reporting-q",
		"TENDER_BASE_URL":             e2eSuite.peers.url + "/tender",
		"ENGINE_BASE_URL":             e2eSuite.peers.url + "/engine",
		"TENDER_ACL_BASE_URL":         e2eSuite.peers.url + "/acl",
		"CATALOG_BASE_URL":            e2eSuite.peers.url + "/catalog",
		"CALLER_GATEWAY":              "cluster.local/ns/gateway/sa/envoy-gateway",
		"CALLER_OPERATOR":             "cluster.local/ns/ops/sa/operator",
		"CALLER_TENDER_DEPARTURE":     "cluster.local/ns/tender-app/sa/tender-departure",
		"CALLER_METRICS_SCRAPER":      "cluster.local/ns/monitoring/sa/prometheus",
	}
}

func environ(env map[string]string) []string {
	out := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

// runBinary runs one of the built binaries to completion and answers its exit code and output.
func runBinary(ctx context.Context, name string, env map[string]string, args []string) (int, string) {
	ctx, cancel := context.WithTimeout(ctx, binaryDeadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, e2eSuite.bins[name], args...)
	cmd.Env = environ(env)
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), string(out)
		}
		return -1, string(out) + err.Error()
	}
	return 0, string(out)
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// process is a binary running in the background. Its exit is reported once on done, and the test's cleanup joins it.
type process struct {
	cmd  *exec.Cmd
	out  *syncBuffer
	done chan int
}

func startProcess(t *testing.T, name string, env map[string]string, args ...string) *process {
	t.Helper()
	p := &process{out: &syncBuffer{}, done: make(chan int, 1)}
	p.cmd = exec.Command(e2eSuite.bins[name], args...)
	p.cmd.Env = environ(env)
	p.cmd.Stdout, p.cmd.Stderr = p.out, p.out
	require.NoError(t, p.cmd.Start())
	exited := make(chan struct{})
	go func() {
		_ = p.cmd.Wait()
		p.done <- p.cmd.ProcessState.ExitCode()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = p.cmd.Process.Kill()
		<-exited
	})
	return p
}

// exit waits for the process to end and answers its exit code, within the deadline.
func (p *process) exit(t *testing.T, within time.Duration) int {
	t.Helper()
	select {
	case code := <-p.done:
		p.done <- code
		return code
	case <-time.After(within):
		t.Fatalf("the process did not exit within %s\n%s", within, p.out.String())
		return -1
	}
}

// terminate sends SIGTERM, as the platform does, and answers the exit code.
func (p *process) terminate(t *testing.T) int {
	t.Helper()
	require.NoError(t, p.cmd.Process.Signal(syscall.SIGTERM))
	return p.exit(t, stopDeadline)
}

// baseURL answers the URL of one of the process's servers ("http" or "metrics"). The process listens on port 0 and logs
// the address it bound, which this reads from its output, so no test picks a port.
func (p *process) baseURL(t *testing.T, server string) string {
	t.Helper()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	deadline := time.After(readyDeadline)
	for {
		if addr, ok := boundAddress(p.out.String(), server); ok {
			_, port, err := net.SplitHostPort(addr)
			require.NoError(t, err)
			return "http://127.0.0.1:" + port
		}
		select {
		case code := <-p.done:
			t.Fatalf("the process exited with %d before it logged the address of its %s server\n%s", code, server, p.out.String())
		case <-deadline:
			t.Fatalf("the process did not log the address of its %s server within %s\n%s", server, readyDeadline, p.out.String())
		case <-tick.C:
		}
	}
}

// boundAddress finds the "server listening" line of a server in the process output.
func boundAddress(output, server string) (string, bool) {
	// The logger writes the message, a tab and the fields as JSON.
	const marker = "server listening\t"
	for _, line := range strings.Split(output, "\n") {
		_, fieldsJSON, found := strings.Cut(line, marker)
		if !found {
			continue
		}
		var fields struct {
			Server string `json:"server"`
			Addr   string `json:"addr"`
		}
		if json.Unmarshal([]byte(fieldsJSON), &fields) == nil && fields.Server == server && fields.Addr != "" {
			return fields.Addr, true
		}
	}
	return "", false
}

var httpClient = &http.Client{Timeout: 10 * time.Second}

func get(t *testing.T, url string, headers map[string]string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	require.NoError(t, err)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := httpClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, resp.Header, body
}

// waitReady polls /readyz until it answers 200, the process exits or the deadline passes.
func waitReady(t *testing.T, p *process, base string) {
	t.Helper()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	deadline := time.After(readyDeadline)
	for {
		select {
		case code := <-p.done:
			t.Fatalf("the process exited with %d before it was ready\n%s", code, p.out.String())
		case <-deadline:
			t.Fatalf("the process was not ready within %s\n%s", readyDeadline, p.out.String())
		case <-tick.C:
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/readyz", nil)
			require.NoError(t, err)
			resp, err := httpClient.Do(req)
			if err != nil {
				continue
			}
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
	}
}
