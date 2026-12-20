package main

import (
	"context"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	eventsadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/inbound/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
	domain "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/service/ingest"
)

// The queues' redrive policy dead-letters a message after five receives (scripts/init-floci.sh, LLD §8.1).
const (
	visibilityTimeout = 60 * time.Second
	maxReceiveCount   = 5
	gaugeInterval     = 30 * time.Second
)

// systemClock reads the host's clock for the apply-lag metric.
type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// consumers builds the consumer of each queue with its dispatcher: the Tender Service's events on tender-reporting-q and
// the engine's task events on wf-workflow-reporting-q, each under its own inbox consumer key (LLD §5.1, §3.9).
func consumers(cfg *config.Config, pool *pgcommon.Pool, m port.Metrics, log port.Logger) ([]func(context.Context) error, error) {
	inbox, err := postgres.NewInbox(pool, eventsadapter.ConsumerTender, eventsadapter.ConsumerWorkflow)
	if err != nil {
		return nil, err
	}
	service := ingest.New(readmodel.New(pool), m, systemClock{})
	queues := []struct {
		url      string
		stream   domain.Stream
		consumer string
	}{
		{cfg.Queues.TenderURL, domain.StreamTender, eventsadapter.ConsumerTender},
		{cfg.Queues.EngineURL, domain.StreamWorkflow, eventsadapter.ConsumerWorkflow},
	}
	runs := make([]func(context.Context) error, 0, len(queues))
	for _, q := range queues {
		dlq, err := events.NewSQSDLQPublisher(events.DLQConfig{
			Region: cfg.Queues.Region, EndpointURL: cfg.Queues.EndpointURL, ConsumerName: "tender-reporting/" + q.consumer, Logger: log,
		})
		if err != nil {
			return nil, fmt.Errorf("%s dead-letter publisher: %w", q.consumer, err)
		}
		d := eventsadapter.NewDispatcher(q.stream, q.consumer, inbox, service, dlq, m, log)
		c, err := events.NewSQSConsumer(events.SQSConfig{
			QueueURL: q.url, Region: cfg.Queues.Region, EndpointURL: cfg.Queues.EndpointURL, Logger: log,
		}, d.Handle,
			events.WithVisibilityTimeout(visibilityTimeout), events.WithMaxReceiveCount(maxReceiveCount),
			events.WithDLQForwarding(dlq), events.WithQueueDepthMetrics(gaugeInterval),
			events.WithConsumerCodec(events.GlueDecodeCodec{}),
		)
		if err != nil {
			return nil, fmt.Errorf("%s consumer: %w", q.consumer, err)
		}
		runs = append(runs, c.Start)
	}
	return runs, nil
}
