package events

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events/mock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port/mocks"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/service/ingest"
)

var (
	tenant = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")
	tender = uuid.MustParse("0198c0a2-0000-7000-8000-000000000001")
	clock  = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
)

// recLogger keeps the fields of each warning; the mock consumer calls the handler on the test's goroutine.
type recLogger struct{ warned []map[string]any }

func (*recLogger) Debug(string, map[string]any) {}
func (*recLogger) Info(string, map[string]any)  {}
func (l *recLogger) Warn(_ string, fields map[string]any) {
	l.warned = append(l.warned, fields)
}
func (*recLogger) Error(string, map[string]any) {}

// claimer runs fn once as the inbox does for a first delivery and records how often it was called.
type claimer struct {
	calls    int
	consumer string
}

func (c *claimer) Process(ctx context.Context, consumer string, _ events.Envelope[json.RawMessage], fn func(context.Context) error) error {
	c.calls++
	c.consumer = consumer
	return fn(ctx)
}

type applied struct {
	tenant uuid.UUID
	stream readmodel.Stream
	at     time.Time
	cmds   []readmodel.Command
}

type ingester struct {
	got []applied
	err error
}

func (i *ingester) Apply(_ context.Context, tenantID uuid.UUID, stream readmodel.Stream, at time.Time, cmds []readmodel.Command) error {
	i.got = append(i.got, applied{tenantID, stream, at, cmds})
	return i.err
}

type rig struct {
	claim   *claimer
	ingest  *ingester
	dlq     *mock.DLQPublisher
	metrics *mocks.MockMetrics
	cons    *mock.Consumer
	log     *recLogger
}

func newRig(t *testing.T, stream readmodel.Stream) *rig {
	t.Helper()
	r := &rig{claim: &claimer{}, ingest: &ingester{}, dlq: &mock.DLQPublisher{}, metrics: mocks.NewMockMetrics(gomock.NewController(t)), log: &recLogger{}}
	d := NewDispatcher(stream, ConsumerTender, r.claim, r.ingest, r.dlq, r.metrics, r.log)
	d.now = func() time.Time { return clock }
	r.cons = &mock.Consumer{QueueURL: "https://sqs.test/q"}
	r.cons.SetHandler(d.Handle)
	return r
}

func envelope(tenantID, typ, data string) events.Envelope[json.RawMessage] {
	return events.Envelope[json.RawMessage]{
		ID: uuid.NewString(), Type: typ, Source: "test", TenantID: tenantID, Timestamp: clock.Add(-time.Minute), Payload: json.RawMessage(data),
	}
}

func restricted() string {
	return `{"tender_id":"` + tender.String() + `","chain_seq":3}`
}

func TestHandleDecodesAndAppliesAnEventUnderItsInboxClaim(t *testing.T) {
	r := newRig(t, readmodel.StreamTender)
	env := envelope(tenant.String(), "TenderRestricted", restricted())

	require.NoError(t, r.cons.Inject(env))

	require.Len(t, r.ingest.got, 1)
	assert.Equal(t, applied{tenant, readmodel.StreamTender, env.Timestamp, []readmodel.Command{readmodel.TenderRestricted{TenderID: tender}}}, r.ingest.got[0])
	assert.Equal(t, 1, r.claim.calls)
	assert.Equal(t, ConsumerTender, r.claim.consumer)
	assert.Empty(t, r.dlq.Sent())
}

func TestHandleDeadLettersWhatNoRedeliveryCanFix(t *testing.T) {
	future := envelope(tenant.String(), "TenderRestricted", restricted())
	future.Timestamp = clock.Add(301 * time.Second)
	badID := envelope(tenant.String(), "TenderRestricted", restricted())
	badID.ID = "not-a-uuid"
	cases := map[string]struct {
		env    events.Envelope[json.RawMessage]
		reason string
	}{
		"bad id":         {badID, ReasonInvalidEnvelope},
		"no tenant":      {envelope("", "TenderRestricted", restricted()), ReasonInvalidEnvelope},
		"bad tenant":     {envelope("not-a-uuid", "TenderRestricted", restricted()), ReasonInvalidEnvelope},
		"nil tenant":     {envelope(uuid.Nil.String(), "TenderRestricted", restricted()), ReasonInvalidEnvelope},
		"future time":    {future, ReasonFutureTime},
		"bad payload":    {envelope(tenant.String(), "TenderRestricted", `{"chain_seq":0}`), ReasonSchemaViolation},
		"payload is not": {envelope(tenant.String(), "TenderWon", `[1]`), ReasonSchemaViolation},
	}
	for name, c := range cases {
		r := newRig(t, readmodel.StreamTender)

		require.NoError(t, r.cons.Inject(c.env), name)

		sent := r.dlq.Sent()
		require.Len(t, sent, 1, name)
		assert.Equal(t, c.reason, sent[0].Reason, name)
		assert.Zero(t, r.claim.calls, name)
		assert.Empty(t, r.ingest.got, name)
	}
}

func TestHandleAcknowledgesAnUnknownTypeAndCountsIt(t *testing.T) {
	r := newRig(t, readmodel.StreamWorkflow)
	r.metrics.EXPECT().EventDropped("unknown_type")

	require.NoError(t, r.cons.Inject(envelope(tenant.String(), "WorkflowInstanceStarted", `{}`)))

	assert.Zero(t, r.claim.calls)
	assert.Empty(t, r.dlq.Sent())
}

func TestHandleSkipsATaskOfAnotherWorkflowAndCountsIt(t *testing.T) {
	for name, data := range map[string]string{
		"subject":      `{"task_id":"0198c0a2-0000-7000-8000-000000000020","subject_id":"order-17","business_key":"0198c0a2-0000-7000-8000-000000000010","node_key":"n","department_id":"0198c0a2-0000-7000-8000-0000000000a1"}`,
		"business key": `{"task_id":"0198c0a2-0000-7000-8000-000000000020","subject_id":"0198c0a2-0000-7000-8000-000000000001","business_key":"x","node_key":"n","department_id":"0198c0a2-0000-7000-8000-0000000000a1"}`,
	} {
		r := newRig(t, readmodel.StreamWorkflow)
		r.metrics.EXPECT().EventDropped("not_tender")

		require.NoError(t, r.cons.Inject(envelope(tenant.String(), "WorkflowTaskCreated", data)), name)

		assert.Zero(t, r.claim.calls, name)
		assert.Empty(t, r.dlq.Sent(), name)
	}
}

func TestHandleLogsAnEventWithItsTenantTypeTenderIdEventIdAndTraceId(t *testing.T) {
	r := newRig(t, readmodel.StreamTender)
	env := envelope(tenant.String(), "TenderWon", `[1]`)
	env.TraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	withTender := envelope(tenant.String(), "TenderRestricted", `{"tender_id":"`+tender.String()+`","chain_seq":"x"}`)
	withTender.TraceID = env.TraceID

	require.NoError(t, r.cons.Inject(env))
	require.NoError(t, r.cons.Inject(withTender))

	require.Len(t, r.log.warned, 2)
	assert.Equal(t, map[string]any{
		"stream": "tender-reporting-q", "tenant_id": tenant.String(), "type": "TenderWon", "event_id": env.ID, "trace_id": env.TraceID, "reason": ReasonSchemaViolation,
	}, r.log.warned[0], "no Tender id when the payload has none")
	assert.Equal(t, tender.String(), r.log.warned[1]["tender_id"])
	assert.Equal(t, tenant.String(), r.log.warned[1]["tenant_id"])
	assert.Equal(t, withTender.ID, r.log.warned[1]["event_id"])
}

func TestHandleLeavesAFailedApplyForRedelivery(t *testing.T) {
	r := newRig(t, readmodel.StreamTender)
	boom := errors.New("database down")
	r.ingest.err = boom

	err := r.cons.Inject(envelope(tenant.String(), "TenderRestricted", restricted()))

	assert.ErrorIs(t, err, boom)
	assert.Empty(t, r.dlq.Sent())
}

func TestHandleAcknowledgesAnEventOfADeletedTenant(t *testing.T) {
	r := newRig(t, readmodel.StreamTender)
	r.ingest.err = ingest.ErrTenantDeleted

	err := r.cons.Inject(envelope(tenant.String(), "TenderRestricted", restricted()))

	assert.NoError(t, err)
	assert.Empty(t, r.dlq.Sent())
}

// failingDLQ refuses every send, as an unreachable dead-letter queue does.
type failingDLQ struct {
	*mock.DLQPublisher
	err   error
	sends int
}

func (f *failingDLQ) SendToDLQ(context.Context, string, []byte, map[string]string, string) error {
	f.sends++
	return f.err
}

func TestHandleLeavesAMessageForRedeliveryWhenTheDeadLetterSendFails(t *testing.T) {
	r := newRig(t, readmodel.StreamTender)
	dlq := &failingDLQ{DLQPublisher: r.dlq, err: errors.New("queue unreachable")}
	r.cons.SetHandler(NewDispatcher(readmodel.StreamTender, ConsumerTender, r.claim, r.ingest, dlq, r.metrics, r.log).Handle)

	err := r.cons.Inject(envelope("", "TenderRestricted", restricted()))

	assert.ErrorIs(t, err, dlq.err)
	assert.Equal(t, 1, dlq.sends)
	assert.Zero(t, r.claim.calls)
}

func TestHandleWithoutASourceMessageFailsTheDeadLetter(t *testing.T) {
	r := newRig(t, readmodel.StreamTender)
	d := NewDispatcher(readmodel.StreamTender, ConsumerTender, r.claim, r.ingest, r.dlq, r.metrics, r.log)

	err := d.Handle(context.Background(), envelope("", "TenderRestricted", restricted()))

	assert.ErrorContains(t, err, "no source message")
}
