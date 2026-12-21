package main

import (
	"context"
	"fmt"
	"time"
)

// inboxRetention is how long a processed event id stays in the inbox (LLD §3.9).
const inboxRetention = 8 * 24 * time.Hour

// inboxBatch is the number of inbox rows one delete removes.
const inboxBatch = 1000

// inboxConsumers are the two consumers whose rows share processed_events (LLD §3.9).
var inboxConsumers = []string{"tender_reporting", "wf_reporting"}

// inboxPruner deletes one consumer's rows older than the retention, in batches, and answers how many.
type inboxPruner func(ctx context.Context, retention time.Duration, batch int) (int64, error)

// pruneInbox prunes each consumer's rows older than the retention (LLD §7.1 item 1). The platform library prunes one
// consumer at a time.
func pruneInbox(ctx context.Context, prunes map[string]inboxPruner) (map[string]int, error) {
	deleted := 0
	for _, consumer := range inboxConsumers {
		n, err := prunes[consumer](ctx, inboxRetention, inboxBatch)
		deleted += int(n)
		if err != nil {
			return map[string]int{"deleted": deleted}, fmt.Errorf("prune processed events of %s: %w", consumer, err)
		}
	}
	return map[string]int{"deleted": deleted}, nil
}
