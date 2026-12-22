//go:build e2e

package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	flociImage  = "floci/floci:2.1.0-compat@sha256:bb98b11f837bdacdda21ce6635a0773509e50aa471c35be9332a9efef502127c"
	flociRegion = "ap-south-1"
	flociAcct   = "000000000000"
	eventWait   = 90 * time.Second
)

// queues is the SQS emulator with the worker's two queues and their dead-letter queues, as scripts/init-floci.sh makes them.
type queues struct {
	client   *sqs.Client
	endpoint string
}

func startQueues(t *testing.T) *queues {
	t.Helper()
	ctx := context.Background()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        flociImage,
			ExposedPorts: []string{"4566/tcp"},
			Env:          map[string]string{"FLOCI_DEFAULT_REGION": flociRegion, "FLOCI_DEFAULT_ACCOUNT_ID": flociAcct},
			WaitingFor:   wait.ForListeningPort("4566/tcp").WithStartupTimeout(3 * time.Minute),
		},
		Started: true,
	})
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(c) })
	require.NoError(t, err)
	host, err := c.Host(ctx)
	require.NoError(t, err)
	port, err := c.MappedPort(ctx, "4566/tcp")
	require.NoError(t, err)
	endpoint := fmt.Sprintf("http://%s:%s", host, port.Port())
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(flociRegion),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	require.NoError(t, err)
	q := &queues{client: sqs.NewFromConfig(cfg, func(o *sqs.Options) { o.BaseEndpoint = aws.String(endpoint) }), endpoint: endpoint}
	for _, name := range []string{"tender-reporting-q", "wf-workflow-reporting-q"} {
		q.create(t, name+"-dlq", nil)
		q.create(t, name, map[string]string{
			"RedrivePolicy": fmt.Sprintf(`{"deadLetterTargetArn":"arn:aws:sqs:%s:%s:%s-dlq","maxReceiveCount":"5"}`, flociRegion, flociAcct, name),
		})
	}
	return q
}

func (q *queues) create(t *testing.T, name string, attrs map[string]string) {
	t.Helper()
	_, err := q.client.CreateQueue(context.Background(), &sqs.CreateQueueInput{QueueName: aws.String(name), Attributes: attrs})
	require.NoError(t, err, name)
}

func (q *queues) url(name string) string { return fmt.Sprintf("%s/%s/%s", q.endpoint, flociAcct, name) }

// send puts one event on the named queue and returns its envelope id.
func (q *queues) send(t *testing.T, name, tenant, eventType string, at time.Time, data map[string]any) string {
	t.Helper()
	id := uuid.NewString()
	body, err := json.Marshal(map[string]any{
		"id": id, "type": eventType, "source": "e2e", "specversion": "1.0", "tenant_id": tenant,
		"time": at.Format(time.RFC3339), "data": data,
	})
	require.NoError(t, err)
	_, err = q.client.SendMessage(context.Background(), &sqs.SendMessageInput{QueueUrl: aws.String(q.url(name)), MessageBody: aws.String(string(body))})
	require.NoError(t, err)
	return id
}

// receiveOne waits, within the deadline, for one message on the named queue.
func (q *queues) receiveOne(t *testing.T, name string) string {
	t.Helper()
	deadline := time.Now().Add(eventWait)
	for time.Now().Before(deadline) {
		out, err := q.client.ReceiveMessage(context.Background(), &sqs.ReceiveMessageInput{
			QueueUrl: aws.String(q.url(name)), MaxNumberOfMessages: 1, WaitTimeSeconds: 2,
		})
		require.NoError(t, err)
		if len(out.Messages) > 0 {
			return aws.ToString(out.Messages[0].Body)
		}
	}
	require.FailNow(t, "no message arrived on "+name)
	return ""
}

// eventually polls the query until it counts at least one row, within the deadline.
func eventually(t *testing.T, sql string, args ...any) bool {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), e2eSuite.adminDSN)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	deadline := time.After(eventWait)
	for {
		var n int
		require.NoError(t, conn.QueryRow(context.Background(), `SELECT count(*) FROM (`+sql+`) q`, args...).Scan(&n))
		if n > 0 {
			return true
		}
		select {
		case <-deadline:
			return false
		case <-tick.C:
		}
	}
}

func TestWorkerAppliesTenderAndEngineEventsFromItsQueuesAndDeadLettersAPoisonOne(t *testing.T) {
	q := startQueues(t)
	env := serviceEnv()
	env["AWS_ENDPOINT_URL"] = q.endpoint
	env["TENDER_QUEUE_URL"] = q.url("tender-reporting-q")
	env["ENGINE_QUEUE_URL"] = q.url("wf-workflow-reporting-q")
	p := startProcess(t, "worker", env)
	_ = p.baseURL(t, "http")

	tenant, tender, stage, task := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	// The first event requests a rebuild the fake peers never answer for this tenant; the request is removed so a later
	// test's runner does not claim it first.
	t.Cleanup(func() { forgetTenantState(t, tenant) })
	now := time.Now().UTC().Add(-time.Minute)
	tenderEvent := q.send(t, "tender-reporting-q", tenant.String(), "TenderDetailsChanged", now, map[string]any{
		"tender_id": tender, "chain_seq": 1, "restricted": false, "sector": "energy",
	})
	engineEvent := q.send(t, "wf-workflow-reporting-q", tenant.String(), "WorkflowTaskCreated", now, map[string]any{
		"subject_id": tender.String(), "business_key": stage.String(), "task_id": task, "node_key": "prep", "department_id": uuid.New(),
		"assignee_user_ids": []uuid.UUID{uuid.New()},
	})
	q.send(t, "tender-reporting-q", tenant.String(), "TenderRestricted", now, map[string]any{"chain_seq": 0})

	assert.True(t, eventually(t, `SELECT 1 FROM rm_tender WHERE tenant_id = $1 AND tender_id = $2 AND sector = 'energy'`, tenant, tender), "the Tender event applied")
	assert.True(t, eventually(t, `SELECT 1 FROM rm_task WHERE tenant_id = $1 AND task_id = $2`, tenant, task), "the engine event applied")
	// The claim commits with the rows the two assertions above found (LLD §3.9).
	claim := `SELECT 1 FROM processed_events WHERE event_id = $1::uuid AND consumer = $2`
	assert.True(t, eventually(t, claim, tenderEvent, "tender_reporting"), "the Tender queue claims under its own inbox key")
	assert.True(t, eventually(t, claim, engineEvent, "wf_reporting"), "the engine queue claims under its own inbox key")
	assert.True(t, eventually(t, `SELECT 1 FROM tenant_state WHERE tenant_id = $1 AND (rebuild_requested_at IS NOT NULL OR rebuilding_generation IS NOT NULL)`, tenant), "the first event requested a rebuild, which the runner may already hold")
	assert.Contains(t, q.receiveOne(t, "tender-reporting-q-dlq"), "TenderRestricted", "the poison event went to the dead-letter queue")
	assert.Equal(t, 0, p.terminate(t), p.out.String())
}
