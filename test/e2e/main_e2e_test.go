//go:build e2e

// Package e2e_test is the end-to-end suite: the real server, worker, jobs and migrate binaries of cmd/, built once and
// run as child processes against PostgreSQL in a container, with the HTTP peers an httptest fake.
package e2e_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

const rolePasswd = "e2e-only"

// e2eSuite is what TestMain starts once for every test of the package.
var e2eSuite struct {
	repo     string
	dir      string
	bins     map[string]string
	secrets  string
	pgHost   string
	pgPort   string
	adminDSN string
	peers    *fakePeers
}

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	ctx := context.Background()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: repository root:", err)
		return 1
	}
	dir, err := os.MkdirTemp("", "tender-reporting-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: temp dir:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	e2eSuite.repo, e2eSuite.dir = repo, dir

	if err := buildBinaries(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "e2e: build the binaries:", err)
		return 1
	}
	pg, err := startPostgres(ctx)
	defer func() { _ = testcontainers.TerminateContainer(pg) }()
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: start PostgreSQL:", err)
		return 1
	}
	e2eSuite.peers = startPeers()
	defer e2eSuite.peers.close()

	if err := writeSecrets(); err != nil {
		fmt.Fprintln(os.Stderr, "e2e: secret files:", err)
		return 1
	}
	if code, out := runBinary(ctx, "migrate", baseEnv(), nil); code != 0 {
		fmt.Fprintf(os.Stderr, "e2e: first migration: exit %d\n%s\n", code, out)
		return 1
	}
	if err := setRolePasswords(ctx, pg); err != nil {
		fmt.Fprintln(os.Stderr, "e2e: role passwords:", err)
		return 1
	}
	return m.Run()
}

func buildBinaries(ctx context.Context) error {
	e2eSuite.bins = map[string]string{}
	for _, name := range []string{"server", "worker", "jobs", "migrate"} {
		out := filepath.Join(e2eSuite.dir, name)
		cmd := exec.CommandContext(ctx, "go", "build", "-o", out, "./cmd/"+name)
		cmd.Dir = e2eSuite.repo
		if b, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("go build ./cmd/%s: %w\n%s", name, err, b)
		}
		e2eSuite.bins[name] = out
	}
	return nil
}

func startPostgres(ctx context.Context) (testcontainers.Container, error) {
	c, err := tcpostgres.Run(ctx, "postgres:19.0-alpine@sha256:cac45fb483caee3668946088a1c0532db89d5285c28dbfeac889b4068296e06f",
		tcpostgres.WithDatabase("tender_reporting"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(3*time.Minute)),
	)
	if err != nil {
		return c, err
	}
	if e2eSuite.pgHost, err = c.Host(ctx); err != nil {
		return c, err
	}
	port, err := c.MappedPort(ctx, "5432/tcp")
	if err != nil {
		return c, err
	}
	e2eSuite.pgPort = port.Port()
	e2eSuite.adminDSN = fmt.Sprintf("postgres://postgres:postgres@%s:%s/tender_reporting?sslmode=disable", e2eSuite.pgHost, e2eSuite.pgPort)
	return c, nil
}

// setRolePasswords gives the login roles the migration created without a password the one the secret files hold.
func setRolePasswords(ctx context.Context, pg testcontainers.Container) error {
	for _, role := range []string{"tr_app", "tr_worker"} {
		code, _, err := pg.Exec(ctx, []string{"psql", "-U", "postgres", "-d", "tender_reporting", "-v", "ON_ERROR_STOP=1",
			"-c", fmt.Sprintf("ALTER ROLE %s PASSWORD '%s'", role, rolePasswd)}, tcexec.Multiplexed())
		if err != nil || code != 0 {
			return fmt.Errorf("alter role %s: exit %d: %v", role, code, err)
		}
	}
	return nil
}

func TestMigrateIsIdempotent(t *testing.T) {
	code, out := runBinary(t.Context(), "migrate", baseEnv(), nil)
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "migrations applied")
}
