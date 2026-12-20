//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/db/migrations"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
)

// claimDB is a database of the test's own. The claim and gauge functions read every tenant, so a test that counts
// across tenants cannot share the suite's database with tests that create tenants of their own.
type claimDB struct {
	t     *testing.T
	admin *pgx.Conn
	name  string
}

func newClaimDB(t *testing.T) *claimDB {
	t.Helper()
	dsn := newDatabase(t)
	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))
	conn, err := pgx.Connect(context.Background(), dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	name := dsn[strings.LastIndex(dsn, "/")+1 : strings.Index(dsn, "?")]
	return &claimDB{t: t, admin: conn, name: name}
}

func (d *claimDB) connect(role string) *pgx.Conn {
	d.t.Helper()
	dsn := strings.Replace(roleDSN(role), "/"+database+"?", "/"+d.name+"?", 1)
	conn, err := pgx.Connect(context.Background(), dsn)
	require.NoError(d.t, err)
	d.t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// tenant inserts a tenant_state row and applies set to it, as the administrator.
func (d *claimDB) tenant(set string) uuid.UUID {
	d.t.Helper()
	id := newID()
	_, err := d.admin.Exec(context.Background(), `INSERT INTO tenant_state (tenant_id) VALUES ($1)`, id)
	require.NoError(d.t, err)
	if set != "" {
		_, err = d.admin.Exec(context.Background(), `UPDATE tenant_state SET `+set+` WHERE tenant_id = $1`, id)
		require.NoError(d.t, err)
	}
	return id
}

func claim(t *testing.T, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, lease, max int) []uuid.UUID {
	t.Helper()
	rows, err := q.Query(context.Background(), `SELECT tenant_id FROM claim_rebuild_requests($1, $2)`, lease, max)
	require.NoError(t, err)
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		require.NoError(t, rows.Scan(&id))
		out = append(out, id)
	}
	require.NoError(t, rows.Err())
	return out
}

const requested = `rebuild_requested_at = now()`

func TestClaimTakesTheLeaseClearsTheRequestAndRaisesTheGeneration(t *testing.T) {
	d := newClaimDB(t)
	tenant := d.tenant(requested)

	got := claim(t, d.connect(postgres.RoleWorker), 120, 10)

	assert.Equal(t, []uuid.UUID{tenant}, got)
	var rebuilding, next int
	var requestCleared, leaseHeld bool
	require.NoError(t, d.admin.QueryRow(context.Background(), `
		SELECT rebuilding_generation, next_generation, rebuild_requested_at IS NULL, rebuild_lease_until > clock_timestamp() + interval '100 seconds'
		FROM tenant_state WHERE tenant_id = $1`, tenant).Scan(&rebuilding, &next, &requestCleared, &leaseHeld))
	assert.Equal(t, 2, rebuilding, "the rebuilding generation is the old next_generation")
	assert.Equal(t, 3, next)
	assert.True(t, requestCleared)
	assert.True(t, leaseHeld, "the lease runs for the given seconds")
}

func TestTwoCallersAtOnceGetOneTenantBetweenThem(t *testing.T) {
	d := newClaimDB(t)
	tenant := d.tenant(requested)
	first, err := d.connect(postgres.RoleWorker).Begin(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Rollback(context.Background()) })
	second := d.connect(postgres.RoleWorker)

	// The first caller holds the row in an open transaction, which is the interleaving the test needs.
	assert.Equal(t, []uuid.UUID{tenant}, claim(t, first, 120, 10))
	assert.Empty(t, claim(t, second, 120, 10), "the second caller skips the row the first holds")
	require.NoError(t, first.Commit(context.Background()))
	assert.Empty(t, claim(t, second, 120, 10), "once committed the request is cleared and the lease is held")
}

func TestAClaimSkipsATenantWhoseRowAnotherSessionHolds(t *testing.T) {
	d := newClaimDB(t)
	tenant := d.tenant(requested)
	holder, err := d.admin.Begin(context.Background())
	require.NoError(t, err)
	var held uuid.UUID
	require.NoError(t, holder.QueryRow(context.Background(), `SELECT tenant_id FROM tenant_state WHERE tenant_id = $1 FOR UPDATE`, tenant).Scan(&held))

	assert.Empty(t, claim(t, d.connect(postgres.RoleWorker), 120, 10), "a locked row is skipped, not waited for")
	require.NoError(t, holder.Rollback(context.Background()))
	assert.Equal(t, []uuid.UUID{tenant}, claim(t, d.connect(postgres.RoleWorker), 120, 10), "released, it is claimable again")
}

func TestAClaimReclaimsARebuildWhoseLeaseExpired(t *testing.T) {
	d := newClaimDB(t)
	tenant := d.tenant(`rebuilding_generation = 3, next_generation = 4, rebuild_lease_until = now() - interval '1 second'`)

	got := claim(t, d.connect(postgres.RoleWorker), 120, 10)

	assert.Equal(t, []uuid.UUID{tenant}, got)
	var rebuilding, next int
	require.NoError(t, d.admin.QueryRow(context.Background(), `SELECT rebuilding_generation, next_generation FROM tenant_state WHERE tenant_id = $1`, tenant).Scan(&rebuilding, &next))
	assert.Equal(t, 4, rebuilding, "a new generation replaces the abandoned one")
	assert.Equal(t, 5, next)
}

func TestAClaimLeavesTenantsThatAreNotDue(t *testing.T) {
	d := newClaimDB(t)
	d.tenant(``)
	d.tenant(requested + `, deleted_at = now()`)
	d.tenant(requested + `, rebuild_lease_until = now() + interval '1 hour'`)
	d.tenant(`rebuilding_generation = 2, next_generation = 3, rebuild_lease_until = now() + interval '1 hour'`)

	assert.Empty(t, claim(t, d.connect(postgres.RoleWorker), 120, 10),
		"no request, a deleted tenant, a held lease and a live rebuild are none due")
}

func TestAClaimReturnsAtMostTheGivenNumberOfTenants(t *testing.T) {
	d := newClaimDB(t)
	for range 3 {
		d.tenant(requested)
	}

	assert.Len(t, claim(t, d.connect(postgres.RoleWorker), 120, 2), 2)
	assert.Len(t, claim(t, d.connect(postgres.RoleWorker), 120, 2), 1, "the third is left for the next call")
}

func TestOnlyTheWorkerMayClaimOrReadTheGauges(t *testing.T) {
	d := newClaimDB(t)

	for _, role := range []string{postgres.RoleApp, "tr_migrator"} {
		conn := d.connect(role)
		_, err := conn.Exec(context.Background(), `SELECT * FROM claim_rebuild_requests(120, 1)`)
		assert.Equal(t, "42501", sqlState(err), role+" claim")
		_, err = conn.Exec(context.Background(), `SELECT * FROM reporting_gauges()`)
		assert.Equal(t, "42501", sqlState(err), role+" gauges")
	}
}

func TestGaugesCountTheSeedingTenantsAndTheAgeOfTheOldest(t *testing.T) {
	d := newClaimDB(t)
	worker := d.connect(postgres.RoleWorker)
	read := func() (int64, float64) {
		var n int64
		var age float64
		require.NoError(t, worker.QueryRow(context.Background(), `SELECT seeding_tenants, oldest_seeding_age_seconds FROM reporting_gauges()`).Scan(&n, &age))
		return n, age
	}

	n, age := read()
	assert.Zero(t, n)
	assert.Zero(t, age, "no seeding tenant is an age of zero")

	d.tenant(`created_at = now() - interval '2 hours'`)
	d.tenant(`created_at = now() - interval '1 hour'`)
	d.tenant(`created_at = now() - interval '5 hours', seeded_at = now()`)
	d.tenant(`created_at = now() - interval '6 hours', deleted_at = now()`)
	d.tenant(``)

	n, age = read()
	assert.EqualValues(t, 3, n, "a seeded tenant and a deleted one do not count")
	assert.GreaterOrEqual(t, age, 7200.0, "the oldest seeding tenant began two hours ago")
	assert.Less(t, age, 7200.0+3600, "and not the five- or six-hour-old tenants that are excluded")
}
