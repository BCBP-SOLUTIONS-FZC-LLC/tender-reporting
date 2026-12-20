# Observability

This page lists every metric the Tender Reporting Service emits. The service metrics come from LLD §7.4. The platform metrics come from the Platform Observability Registry of `platform-gincommon`, at the version `go.mod` pins.

`make metrics-lint` fails when a scraped service metric, or one of its labels, is missing from the Tier 3 table below, and when a row's Built value disagrees with the collectors in the source (`.github/scripts/metrics-inventory.py --check`).

## Identity labels

The HTTP library injects three labels on every series. No call site sets them.

| Label | Value |
| :--- | :--- |
| `domain` | `tender_management` |
| `service` | `tender-reporting` |
| `environment` | `local`, `dev`, `test`, `staging` or `prod` |

The tables list each metric's own labels only.

## Naming and label rules

- Service metrics start with `tender_management_tender_reporting_`, written `..._` in the tables.
- A counter ends in `_total`. A duration is a `_seconds` histogram.
- No label ends in `_id`, and none is named `job`. A CronJob's series carry `cronjob`, which the Pushgateway grouping key adds.
- A label holding a peer's value keeps at most 50 distinct values per process.
- Nothing is labelled by tenant, Tender or reader (LLD §7.1 item 2: nothing per tenant is pushed).

`.github/scripts/check-metric-naming.sh` checks these rules in the source.

## Objectives

Over 30 days (LLD §7.4 item 3): 99.9 percent of requests answer without a `5xx`; 99 percent of progress and workload reads finish within 500 ms; 99 percent of analytics reads within 2 s; 99 percent of events are applied within 60 s of their envelope time. The alert rules for these are in [runbooks.md](../runbooks.md).

## Tier 1: platform metrics

The platform libraries record these on the shared registry. The service does not construct them.

| Family | Library | Series |
| :--- | :--- | :--- |
| HTTP server | platform-gincommon | `platform_http_*`, `platform_build_info`, `platform_unclassified_errors_total` |
| Events | platform-events | `platform_messages_*`, `platform_dependency_request_seconds`, `platform_library_info` |
| Database pools | platform-pgcommon | `platform_db_*` |

The dependency series use the `dependency` values `tender-service`, `workflow-engine`, `tender-acl` and `catalog`.

## Tier 2: domain metrics

The service defines none.

## Tier 3: service metrics

| Metric | Type | Labels | Values | Meaning | Built |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `..._security_events_total` | counter | `event` | `tenancy_violation` for a refusal by row-level security or a mesh route whose path tenant differs from the tenant of the call; `caller_not_admitted` for a mesh caller the route does not admit (`TenderReportingCrossTenantViolation` reads both) | Security events by name | yes |
| `..._catalog_code_missing_total` | counter | `code` | `TENDER_BD`, `CONTRACTS` | Department codes the Catalog no longer knows | yes |
| `..._events_dropped_total` | counter | `reason` | `cutoff`, `deleted_tenant`, `unknown_type`, `not_tender` | Events dropped before they changed the read model | yes |
| `..._rebuild_failures_total` | counter | - | - | Rebuilds that gave up after their retries | yes |
| `..._event_apply_lag_seconds` | histogram | `stream` | The consumed stream | Seconds from an event's envelope time to its application | yes |
| `..._rebuild_duration_seconds` | histogram | - | - | Seconds one rebuild took | yes |
| `..._oldest_seeding_age_seconds` | gauge | - | - | Age of the oldest tenant still seeding, read through `reporting_gauges` | yes |
| `..._job_last_success_timestamp_seconds` | gauge | `cronjob` | - | Time of the last run that finished every item | yes |
| `..._job_interval_seconds` | gauge | `cronjob` | - | The CronJob's schedule interval | yes |
| `..._job_stale_after_seconds` | gauge | `cronjob` | - | The CronJob's staleness threshold | yes |
| `..._job_items_total` | counter | `result` | The per-item results of a run | Items a CronJob run handled, by result | yes |

The code does not declare the `cronjob` label of the job series. The Pushgateway's grouping key adds it to every pushed series, and its value is the job's name (`inbox-prune`). The job series are pushed under the job name `tender-reporting-jobs`; Prometheus scrapes them from the Pushgateway with `honor_labels`. The worker exposes the rebuild and lag metrics on its own metrics port, and the API exposes the security, catalog and dependency metrics on its own; nothing per tenant is pushed (LLD §7.1 item 2).

## Alerts

The alert rules read only the series above and the platform series of Tier 1 (`platform_http_*`, `platform_dependency_request_seconds`, `platform_dlq_depth`) and the Kubernetes series `kube_job_status_failed` and `kube_pod_container_status_restarts_total`. Each alert's runbook is a section of [runbooks.md](../runbooks.md). `make alerts-check` runs `promtool` over the rules and their tests.
