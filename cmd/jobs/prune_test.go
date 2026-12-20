package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPruneInboxPrunesBothConsumersOlderThanEightDays(t *testing.T) {
	var seen []string
	prune := func(name string, n int64) inboxPruner {
		return func(_ context.Context, retention time.Duration, batch int) (int64, error) {
			assert.Equal(t, 8*24*time.Hour, retention)
			assert.Equal(t, inboxBatch, batch)
			seen = append(seen, name)
			return n, nil
		}
	}

	items, err := pruneInbox(context.Background(), map[string]inboxPruner{
		"tender_reporting": prune("tender_reporting", 5), "wf_reporting": prune("wf_reporting", 7),
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"tender_reporting", "wf_reporting"}, seen)
	assert.Equal(t, map[string]int{"deleted": 12}, items)
}

func TestPruneInboxReportsWhatItDeletedBeforeAFailure(t *testing.T) {
	items, err := pruneInbox(context.Background(), map[string]inboxPruner{
		"tender_reporting": func(context.Context, time.Duration, int) (int64, error) { return 3, nil },
		"wf_reporting":     func(context.Context, time.Duration, int) (int64, error) { return 1, errors.New("boom") },
	})

	assert.ErrorContains(t, err, "prune processed events of wf_reporting: boom")
	assert.Equal(t, map[string]int{"deleted": 4}, items)
}
