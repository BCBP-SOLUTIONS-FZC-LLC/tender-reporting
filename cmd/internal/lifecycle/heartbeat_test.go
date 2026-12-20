package lifecycle

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestHeartbeatsAreAliveUntilAComponentStalls(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	h := NewHeartbeats(func() time.Time { return now })
	assert.True(t, h.Alive(), "a worker with no component registered is alive")

	h.Beat("tender_reporting")
	h.Beat("rebuild-runner")
	now = now.Add(StallAfter)
	assert.True(t, h.Alive(), "exactly 90 s without a tick is still alive")

	h.Beat("rebuild-runner")
	now = now.Add(time.Second)
	assert.False(t, h.Alive(), "the consumer has not ticked for more than 90 s")

	h.Beat("tender_reporting")
	assert.True(t, h.Alive())
}
