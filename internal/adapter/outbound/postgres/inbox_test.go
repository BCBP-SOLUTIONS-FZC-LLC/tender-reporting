package postgres

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
	"github.com/stretchr/testify/assert"
)

func TestInboxProcessRefusesAConsumerKeyWithoutAStore(t *testing.T) {
	i := &Inbox{stores: map[string]*inbox.Store{}}

	err := i.Process(context.Background(), "other", events.Envelope[json.RawMessage]{}, func(context.Context) error { return nil })

	assert.ErrorContains(t, err, `no store for consumer "other"`)
}

func TestInboxProcessRefusesAnEnvelopeWithoutATenant(t *testing.T) {
	i := &Inbox{stores: map[string]*inbox.Store{"c": nil}}

	err := i.Process(context.Background(), "c", events.Envelope[json.RawMessage]{ID: "e1", TenantID: "x"}, func(context.Context) error { return nil })

	assert.ErrorContains(t, err, "tenant of e1")
}
