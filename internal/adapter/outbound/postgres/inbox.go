package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
)

// Inbox claims an inbound envelope once per consumer key, in the transaction that applies it (LLD §5.1). A failure of
// the function rolls back the claim with the writes, and a repeated envelope id runs nothing.
type Inbox struct {
	stores map[string]*inbox.Store
}

// NewInbox opens one store per consumer key.
func NewInbox(pool *pgcommon.Pool, consumers ...string) (*Inbox, error) {
	i := &Inbox{stores: map[string]*inbox.Store{}}
	for _, c := range consumers {
		s, err := inbox.NewStore(pool, c)
		if err != nil {
			return nil, fmt.Errorf("inbox store %s: %w", c, err)
		}
		i.stores[c] = s
	}
	return i, nil
}

// Process runs fn under the envelope's tenant with the library's transaction in the context, so the read-model store
// writes through it.
func (i *Inbox) Process(ctx context.Context, consumer string, env events.Envelope[json.RawMessage], fn func(ctx context.Context) error) error {
	s, ok := i.stores[consumer]
	if !ok {
		return fmt.Errorf("inbox: no store for consumer %q", consumer)
	}
	tenant, err := uuid.Parse(env.TenantID)
	if err != nil {
		return fmt.Errorf("inbox: tenant of %s: %w", env.ID, err)
	}
	return s.Process(WithTenant(ctx, tenant), env, func(ctx context.Context, tx pgcommon.Tx) error {
		return fn(context.WithValue(ctx, txKey{}, tx))
	})
}
