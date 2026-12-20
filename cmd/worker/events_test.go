package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/cmd/internal/lifecycle"
)

func TestPollObserverBeatsOnEveryReceiveOutcome(t *testing.T) {
	now := time.Unix(1_000, 0)
	beats := lifecycle.NewHeartbeats(func() time.Time { return now })
	observe := pollObserver(beats.Beat, "wf_reporting")

	observe(0, time.Time{}, nil)
	now = now.Add(lifecycle.StallAfter - time.Second)
	assert.True(t, beats.Alive(), "an empty long poll is a tick")

	observe(0, time.Time{}, nil)
	now = now.Add(lifecycle.StallAfter - time.Second)
	assert.True(t, beats.Alive(), "an idle queue keeps the consumer alive")

	observe(3, now, nil)
	observe(0, time.Time{}, errors.New("sqs unreachable"))
	now = now.Add(lifecycle.StallAfter - time.Second)
	assert.True(t, beats.Alive(), "a receive that found messages or failed is a tick too")

	now = now.Add(2 * time.Second)
	assert.False(t, beats.Alive(), "a consumer that stops polling stalls the liveness")
}

func TestWithHeartbeatRegistersTheConsumerAtStart(t *testing.T) {
	now := time.Unix(1_000, 0)
	beats := lifecycle.NewHeartbeats(func() time.Time { return now })
	boom := errors.New("consumer stopped")
	run := withHeartbeat(beats.Beat, "tender_reporting", func(context.Context) error { return boom })

	err := run(context.Background())

	require.ErrorIs(t, err, boom)
	assert.True(t, beats.Alive())
	now = now.Add(lifecycle.StallAfter + time.Second)
	assert.False(t, beats.Alive(), "a consumer that never polls fails the liveness once the stall time passes")
}
