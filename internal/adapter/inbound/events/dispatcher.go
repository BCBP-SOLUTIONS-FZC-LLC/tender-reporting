// Package events dispatches the events of the two consumed queues to the ingest service (LLD §5.1).
package events

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/service/ingest"
)

// Consumer keys of the inbox, one per queue (LLD §3.9).
const (
	ConsumerTender   = "tender_reporting"
	ConsumerWorkflow = "wf_reporting"
)

// Reasons a message is dead-lettered by the dispatcher.
const (
	ReasonInvalidEnvelope = "invalid_envelope"
	ReasonFutureTime      = "future_time_clamp"
	ReasonSchemaViolation = "schema_violation"
)

// futureLimit is how far ahead of now an envelope time may be.
const futureLimit = 300 * time.Second

// Claimer runs fn once per envelope and consumer key, with the claim in fn's transaction.
type Claimer interface {
	Process(ctx context.Context, consumer string, env events.Envelope[json.RawMessage], fn func(ctx context.Context) error) error
}

// Ingester applies the commands of one event in the transaction of the context.
type Ingester interface {
	Apply(ctx context.Context, tenantID uuid.UUID, stream readmodel.Stream, eventTime time.Time, cmds []readmodel.Command) error
}

type Dispatcher struct {
	stream   readmodel.Stream
	consumer string
	inbox    Claimer
	ingest   Ingester
	dlq      events.DLQPublisher
	metrics  port.Metrics
	log      port.Logger
	now      func() time.Time
}

func NewDispatcher(stream readmodel.Stream, consumer string, inbox Claimer, ingest Ingester, dlq events.DLQPublisher, m port.Metrics, log port.Logger) *Dispatcher {
	return &Dispatcher{stream: stream, consumer: consumer, inbox: inbox, ingest: ingest, dlq: dlq, metrics: m, log: log, now: time.Now}
}

// Handle is the consumer's handler. A returned error leaves the message on the queue for redelivery.
func (d *Dispatcher) Handle(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	tenant, err := uuid.Parse(env.TenantID)
	// The inbox keys its claim on the envelope id as a UUID (LLD §3.9), so any other id can never be claimed.
	if _, idErr := uuid.Parse(env.ID); err != nil || tenant == uuid.Nil || idErr != nil {
		return d.deadLetter(ctx, env, ReasonInvalidEnvelope)
	}
	if env.Timestamp.After(d.now().Add(futureLimit)) {
		return d.deadLetter(ctx, env, ReasonFutureTime)
	}
	cmds, err := readmodel.Decode(d.stream, env.Type, env.Timestamp, env.Payload)
	switch {
	case errors.Is(err, readmodel.ErrUnknownType):
		d.metrics.EventDropped("unknown_type")
		d.log.Warn("inbound event of an unknown type", d.fields(env))
		return nil
	case errors.Is(err, readmodel.ErrNotTender):
		d.metrics.EventDropped("not_tender")
		d.log.Warn("inbound task event of another workflow", d.fields(env))
		return nil
	case err != nil:
		return d.deadLetter(ctx, env, ReasonSchemaViolation)
	}
	err = d.inbox.Process(ctx, d.consumer, env, func(ctx context.Context) error {
		return d.ingest.Apply(ctx, tenant, d.stream, env.Timestamp, cmds)
	})
	if errors.Is(err, ingest.ErrTenantDeleted) {
		return nil // the transaction rolled back, so no inbox row stands (LLD §2.3 item 9)
	}
	return err //nolint:wrapcheck // the consumer redelivers on any error
}

// fields are the log fields of an event: its tenant, type, event id and trace id, and its Tender id where the payload
// names one (LLD §7.4 item 1). An engine task names its Tender in `subject_id`.
func (d *Dispatcher) fields(env events.Envelope[json.RawMessage]) map[string]any {
	out := map[string]any{"stream": string(d.stream), "tenant_id": env.TenantID, "type": env.Type, "event_id": env.ID, "trace_id": env.TraceID}
	var p struct {
		TenderID  string `json:"tender_id"`
		SubjectID string `json:"subject_id"`
	}
	if json.Unmarshal(env.Payload, &p) != nil {
		return out
	}
	for _, id := range []string{p.TenderID, p.SubjectID} {
		if _, err := uuid.Parse(id); err == nil {
			out["tender_id"] = id
			break
		}
	}
	return out
}

// deadLetter forwards the original transport message to the queue's dead-letter queue; the consumer then deletes it.
func (d *Dispatcher) deadLetter(ctx context.Context, env events.Envelope[json.RawMessage], reason string) error {
	fields := d.fields(env)
	fields["reason"] = reason
	d.log.Warn("inbound event dead-lettered", fields)
	src, ok := events.SourceMessageFromContext(ctx)
	if !ok {
		return errors.New("events: no source message to dead-letter")
	}
	return d.dlq.SendToDLQ(ctx, src.QueueURL, src.Body, src.Attributes, reason) //nolint:wrapcheck // the consumer redelivers on any error
}
