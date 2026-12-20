# Runbooks

One heading per alert of LLD §7.4. Each alert's rule is in `tender_reporting_alerts.yaml`, which arrives with the chart. The steps below are skeletons: each runbook is written with its alert.

## TenderReportingAvailabilityFastBurn

Fires when the availability budget burns 14.4x over 1 hour and 5 minutes (page). First check: the database and recent deploys. Runbook to be written with the alert.

## TenderReportingAvailabilitySlowBurn

Fires when the availability budget burns 6x over 6 hours and 30 minutes (ticket). First check: the database and recent deploys. Runbook to be written with the alert.

## TenderReportingViewLatencyFastBurn

Fires when the progress and workload latency budget burns 14.4x over 1 hour and 5 minutes (page). First check: the database, TAC-5 and the engine. Runbook to be written with the alert.

## TenderReportingViewLatencySlowBurn

Fires when the progress and workload latency budget burns 6x over 6 hours and 30 minutes (ticket). First check: the database, TAC-5 and the engine. Runbook to be written with the alert.

## TenderReportingAnalyticsLatencyFastBurn

Fires when the analytics latency budget burns 14.4x over 1 hour and 5 minutes, with at least 20 analytics requests in the long window (page). First check: the slow report queries. Runbook to be written with the alert.

## TenderReportingAnalyticsLatencySlowBurn

Fires when the analytics latency budget burns 6x over 6 hours and 30 minutes, with at least 20 analytics requests in the long window (ticket). First check: the slow report queries. Runbook to be written with the alert.

## TenderReportingFreshnessFastBurn

Fires when the freshness budget burns 14.4x over 1 hour and 5 minutes (page). First check: the queue depth, the worker replicas and the database. Runbook to be written with the alert.

## TenderReportingFreshnessSlowBurn

Fires when the freshness budget burns 6x over 6 hours and 30 minutes (ticket). First check: the queue depth, the worker replicas and the database. Runbook to be written with the alert.

## TenderReportingCrossTenantViolation

Fires on any tenancy violation in 5 minutes (page). First check: treat it as a security incident. Runbook to be written with the alert.

## TenderReportingTenderAclDegraded

Fires when, over 10 minutes, at least 10 TAC-5 calls were made and more than half failed, for 10 minutes (ticket). First check: the Tender ACL Service. Runbook to be written with the alert.

## TenderReportingEngineDegraded

Fires when, over 10 minutes, at least 10 engine calls were made and more than half failed, for 10 minutes (ticket). First check: the Workflow Engine. Runbook to be written with the alert.

## TenderReportingDeadLetters

Fires when a dead-letter queue holds a message for 5 minutes (ticket). First check: read the message's reason, then redrive or discard it. Runbook to be written with the alert.

## TenderReportingRebuildFailing

Fires when a rebuild failed in the last hour (ticket). First check: the runner's log for the tenant and the dependency. Runbook to be written with the alert.

## TenderReportingSeedingSlow

Fires when the oldest seeding tenant has been seeding for 30 minutes (ticket). First check: the runner and the export. Runbook to be written with the alert.

## TenderReportingCatalogCodeMissing

Fires when the Catalog no longer knows `TENDER_BD` or `CONTRACTS` (ticket). First check: align the configuration with the Catalog. Runbook to be written with the alert.

## TenderReportingJobStale

Fires when the CronJob has not succeeded within its stale-after time (ticket). First check: the job's last run. Runbook to be written with the alert.

## TenderReportingJobNeverSucceeded

Fires when the CronJob has pushed an interval for two intervals and no success (ticket). First check: the job's runs since the deploy. Runbook to be written with the alert.

## TenderReportingCronJobRunFailed

Fires when Kubernetes reports a failed Job of the CronJob, the migration Job excluded (ticket). First check: the job's last run. Runbook to be written with the alert.

## TenderReportingPodRestarting

Fires when a pod restarted more than 3 times in 30 minutes (ticket). First check: the pod's logs and events. Runbook to be written with the alert.
