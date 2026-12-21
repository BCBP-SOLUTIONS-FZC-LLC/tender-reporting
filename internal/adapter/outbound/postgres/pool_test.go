package postgres

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pgdomain "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/domain"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
)

func reader(info RoleInfo, err error) RoleReader {
	return func(context.Context) (RoleInfo, error) { return info, err }
}

func TestCheckRoleAcceptsTheExpectedRoleAndRefusesAnyOther(t *testing.T) {
	ctx := context.Background()
	app := PoolSpec{Name: "app", Role: RoleApp, TenantScoped: true}
	worker := PoolSpec{Name: "worker", Role: RoleWorker, TenantScoped: true}

	require.NoError(t, CheckRole(ctx, reader(RoleInfo{Name: RoleApp}, nil), app))
	require.NoError(t, CheckRole(ctx, reader(RoleInfo{Name: RoleWorker}, nil), worker))

	err := CheckRole(ctx, reader(RoleInfo{Name: RoleWorker}, nil), app)
	require.ErrorIs(t, err, ErrWrongRole)
	assert.Contains(t, err.Error(), "expected tr_app")

	err = CheckRole(ctx, reader(RoleInfo{Name: RoleApp, BypassesRLS: true}, nil), app)
	require.ErrorIs(t, err, ErrWrongRole, "a tenant-scoped pool must stay under row-level security")

	require.NoError(t, CheckRole(ctx, reader(RoleInfo{Name: RoleApp, BypassesRLS: true}, nil), PoolSpec{Name: "x", Role: RoleApp}),
		"a pool that carries no tenant may hold any attribute of its own role")

	err = CheckRole(ctx, reader(RoleInfo{}, errors.New("conn refused")), app)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrWrongRole)
}

func TestPoolConfigCarriesTheTimeoutsAndTheTenantSetting(t *testing.T) {
	db := config.Database{StatementTimeout: 5 * time.Second, LockTimeout: 2 * time.Second, PGBouncerMode: true}
	cfg := poolConfig(PoolSpec{Name: "app", MaxConns: 20, TenantScoped: true}, db, "postgres://x", &recLog{})
	assert.NotNil(t, cfg.Tracer)
	assert.Equal(t, "postgres://x", cfg.DSN)
	assert.Equal(t, int32(20), cfg.MaxConns)
	assert.Equal(t, 5*time.Second, cfg.StatementTimeout)
	assert.Equal(t, 2*time.Second, cfg.LockTimeout)
	assert.True(t, cfg.PGBouncerMode)
	assert.NotNil(t, cfg.GUCProvider)

	cfg = poolConfig(PoolSpec{Name: "analytics", StatementTimeout: 15 * time.Second}, db, "postgres://x", &recLog{})
	assert.Nil(t, cfg.GUCProvider, "a pool without a tenant sets none")
	assert.Equal(t, 15*time.Second, cfg.StatementTimeout)
}

func TestOpenFailsWithoutACredentialOrWithABadURL(t *testing.T) {
	_, err := Open(context.Background(), PoolSpec{Name: "app"}, config.Database{}, &recLog{})
	require.ErrorIs(t, err, config.ErrSecretUnset)

	path := filepath.Join(t.TempDir(), "db")
	require.NoError(t, os.WriteFile(path, []byte("not a url"), 0o600))
	_, err = Open(context.Background(), PoolSpec{Name: "app", URLFile: config.SecretFile(path)}, config.Database{}, &recLog{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "app pool")
}

type recLog struct{ msgs []string }

func (l *recLog) Debug(m string, _ map[string]any) { l.msgs = append(l.msgs, "debug:"+m) }
func (l *recLog) Info(m string, _ map[string]any)  { l.msgs = append(l.msgs, "info:"+m) }
func (l *recLog) Warn(m string, _ map[string]any)  { l.msgs = append(l.msgs, "warn:"+m) }
func (l *recLog) Error(m string, _ map[string]any) { l.msgs = append(l.msgs, "error:"+m) }

func TestLoggerAdapterPassesLevelsAndFields(t *testing.T) {
	rec := &recLog{}
	l := NewLogger(rec)
	l.Debug("a")
	l.Info("b", pgdomain.Field{Key: "k", Value: 1})
	l.Warn("c")
	l.Error("d")
	assert.Equal(t, []string{"debug:a", "info:b", "warn:c", "error:d"}, rec.msgs)
	assert.Equal(t, map[string]any{"k": 1}, fields([]pgdomain.Field{{Key: "k", Value: 1}}))
	assert.Nil(t, fields(nil))
}
