package postgres

import (
	"context"
	"fmt"
	"io/fs"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// MigrationLockTimeout is the migration Job's lock_timeout (LLD §8.1 item 4).
const MigrationLockTimeout = 5 * time.Second

// Migrate applies the platform-events inbox migration, then the service's own, which add the tenant policies and grants
// of the inbox table (LLD §3.9, §7.1). The DSN is the direct connection of the migration role.
func Migrate(ctx context.Context, dsn string, migrations fs.FS, log port.Logger) error {
	logger := NewLogger(log)
	if err := inbox.ApplySchema(ctx, &migrate.Runner{DSN: dsn, Logger: logger, LockTimeout: MigrationLockTimeout}); err != nil {
		return fmt.Errorf("inbox migrations: %w", err)
	}
	service := &migrate.Runner{FS: migrations, DSN: dsn, Logger: logger, LockTimeout: MigrationLockTimeout}
	if err := service.Up(ctx); err != nil {
		return fmt.Errorf("service migrations: %w", err)
	}
	return nil
}
