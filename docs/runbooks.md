# Runbooks

One section per group of alerts in LLD §7.4. Each alert's `runbook_url` is the anchor of its section, and the rules are in `deploy/helm/tender-reporting/files/tender_reporting_alerts.yaml`. Severity `page` calls the on-call engineer; `ticket` opens a ticket.

Three facts apply to every section:

- Reporting owns no source data. A read model that is wrong or stale is rebuilt from the Tender Service and the Workflow Engine through the rebuild route, and the current generation keeps serving until the new one flips (LLD §2.3, §7.3).
- The metric names are in [observability](observability/README.md). Every series carries `domain`, `service` and `environment`.
- The service runs in namespace `tender-app`: the Deployments `tender-reporting` and `tender-reporting-worker`, the CronJob `tender-reporting-inbox-prune` and the Job `tender-reporting-migrate`.

## Availability

Alerts: `TenderReportingAvailabilityFastBurn` (page), `TenderReportingAvailabilitySlowBurn` (ticket). More than 0.1 percent of requests answer `5xx`, burning the 99.9 percent objective 14.4x too fast over 1 hour and 5 minutes, or 6x over 6 hours and 30 minutes. Probes and `/metrics` are not counted.

1. Group `platform_http_requests_total{status_class="5xx"}` by `route` to find the failing routes, and read the logs of the API pods for the error code.
2. `SERVICE_UNAVAILABLE` points at PostgreSQL: check the pooler, `platform_db_*` and the statement timeouts (5 s; 15 s for an analytics query).
3. `TENDER_ACL_UNAVAILABLE`, `DEPARTMENTS_UNAVAILABLE` and `WORKFLOW_ENGINE_UNAVAILABLE` point at a peer: see the sections for those peers.
4. A rollout that began just before the burn is rolled back with `helm rollback`; the migration Job runs only on install and upgrade.

## Latency

Alerts: `TenderReportingViewLatencyFastBurn`, `TenderReportingViewLatencySlowBurn`, `TenderReportingAnalyticsLatencyFastBurn`, `TenderReportingAnalyticsLatencySlowBurn`. The progress and workload reads exceed 500 ms, or an analytics read exceeds 2 s, for more than 1 percent of requests. The analytics alerts need at least 20 analytics requests in the long window.

1. Find the route and, for analytics, the report from the trace of a slow request.
2. A view read also waits on the Tender ACL Service, the Catalog and the engine: compare `platform_dependency_request_seconds` by `dependency`. A slow peer is that peer's incident.
3. A slow report query: read its plan with `EXPLAIN` on the read-model tables of the tenant, and look for a tenant with an unusually large number of Tenders.
4. A rebuild in progress loads the database; check `oldest_seeding_age_seconds` and the worker's rebuild log lines.

## Freshness

Alerts: `TenderReportingFreshnessFastBurn`, `TenderReportingFreshnessSlowBurn`. More than 1 percent of events are applied later than 60 seconds after their envelope time, so views and reports lag the Tender Service and the engine.

1. Read `platform_queue_depth` for `tender-reporting-q` and `wf-workflow-reporting-q`. A growing depth with healthy workers means the workers cannot keep up: check that the worker autoscaler is scaling and raise `worker.replicas.max`.
2. A growing depth with failing workers: read the worker logs and `platform_messages_*` for the failing event type.
3. A slow database slows every apply: check the pooler and lock waits, including a long rebuild flip waiting on the tenant's exclusive lock.
4. A queue that is empty but a lag that persists means events arrive late from the publisher; ask the Tender or Workflow team.

## Tenancy violation

Alert: `TenderReportingCrossTenantViolation` (page). Row-level security refused a statement that touched another tenant's rows and the caller received `500 INTERNAL_ERROR`, or a mesh route refused a path tenant that differs from the tenant of the call (`security_events_total{event="tenancy_violation"}`), or a mesh route refused a caller that is not on its allow-list (`security_events_total{event="caller_not_admitted"}`). The alert's `event` label names which.

1. Treat it as a security incident: tell the security owner before you investigate.
2. The log line carries the route or event type, the tenant in the request, and the trace id. Find the caller from the trace.
3. A defect in a query that forgot to set the tenant is fixed and released; the refused statement changed no data.
4. For `caller_not_admitted`, the mesh policy let through a principal that the route's allow-list refuses. Find the principal in the trace and compare the AuthorizationPolicy with the chart's `mesh.callers`.

## Tender ACL

Alert: `TenderReportingTenderAclDegraded` (ticket). More than half of the TAC-5 calls fail over 10 minutes. Progress, workload and report reads answer `503 TENDER_ACL_UNAVAILABLE`, and nothing restricted is shown.

1. Check the Tender ACL Service's health and its own alerts.
2. Check the mesh: the `tender-acl` DestinationRule may have ejected every endpoint of the peer.
3. Reads recover as soon as the peer answers; nothing in Reporting needs repair.

## Engine

Alert: `TenderReportingEngineDegraded` (ticket). More than half of the Workflow Engine calls fail over 10 minutes. A reader's own workload answers `503 WORKFLOW_ENGINE_UNAVAILABLE`; a department's workload, reports and progress still answer. A rebuild's open-task read fails its page and retries with backoff.

1. Check the Execution Service's health, and that the system caller of the internal task list is admitted there.
2. A `403` from the open-task read means the engine's admission of Reporting is not deployed; the Workflow team owns it.
3. Reads recover when the peer answers; a rebuild that gave up is requested again (see Rebuild).

## Dead letters

Alert: `TenderReportingDeadLetters` (ticket). A dead-letter queue of `tender-reporting-q` or `wf-workflow-reporting-q` holds a message for 5 minutes.

1. Read the message and its reason attribute. A message that fails its schema is a publisher defect; tell the Tender or Workflow team.
2. After the cause is fixed, redrive the queue from the SQS console. An event applies once whatever the number of redeliveries, because the inbox claims it.
3. An event type this version does not know is acknowledged and never reaches the dead-letter queue; it is counted on `events_dropped_total{reason="unknown_type"}`. A task event of another workflow (a subject or business key that is not a UUID) is skipped the same way and counted on `events_dropped_total{reason="not_tender"}`.

## Rebuild

Alerts: `TenderReportingRebuildFailing`, `TenderReportingSeedingSlow` (ticket). A rebuild gave up after 12 attempts, or a tenant has been seeding for 30 minutes.

1. Read the status of the tenant with `GET /api/v1/internal/tenants/{tenant_id}/rebuild`, and the runner's log lines for the tenant, which name the failing peer and page.
2. A failing Tender export or engine open-task read is that peer's incident (during the Tender Service's restore hold the export still answers). See Engine.
3. The current generation keeps serving while a rebuild fails; after its lease expires another runner resumes the tenant with a new generation and removes the half-built one.
4. A tenant that is stuck seeding for good is asked again with `POST /api/v1/internal/tenants/{tenant_id}/rebuild`.

## Catalog code

Alert: `TenderReportingCatalogCodeMissing` (ticket). The Catalog no longer knows the department code in the alert (`TENDER_BD` or `CONTRACTS`), so the reports' Contracts readers or the department views cannot resolve it.

1. Ask the IAM team whether the code was renamed or removed in the Catalog.
2. Align the service's configuration with the Catalog and release it.

## Job stale

Alerts: `TenderReportingJobStale`, `TenderReportingJobNeverSucceeded`, `TenderReportingCronJobRunFailed` (ticket). The CronJob `inbox-prune` has not succeeded within its stale-after time, has run two intervals with no success, or Kubernetes reports a failed Job.

1. List the Jobs of the CronJob with `kubectl get jobs -n tender-app` and read the failed pod's log.
2. A failed push to the Pushgateway fails the run: check the Pushgateway's address and the CronJob's network policy.
3. A database failure on the prune leaves `processed_events` rows in place; the next run takes them. The table grows by one row per consumed event, so a delay of days is harmless.
4. A CronJob that never ran since the deploy: check that it is not suspended and that `startingDeadlineSeconds` has not been missed.

## Pod restarting

Alert: `TenderReportingPodRestarting` (ticket). A `tender-reporting` or `tender-reporting-worker` container restarted more than 3 times in 30 minutes.

1. Read the previous container's log and the pod's events: an out-of-memory kill, a failed liveness probe or a crash at start.
2. A worker that fails liveness has a consumer or the rebuild runner that has not ticked for 90 seconds; the log names the component.
3. A pod that refuses to start names the setting or the database role it failed on; the service checks each pool's role at start (LLD §6.1 item 4).
