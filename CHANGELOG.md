# Changelog

All notable changes are listed here, newest first. Versions follow `VERSIONING.md`.

## Unreleased

### Added

- **Helm chart, alert rules and runbooks.** The chart in `deploy/helm/tender-reporting` ships the API and worker Deployments with their autoscalers and disruption budgets, the `inbox-prune` CronJob, the migration hook Job, the mesh policies for the gateway, the Tender departure job, the operator tooling and the metrics scraper, the network policies, and the PrometheusRule of the alert rules in `files/`. Every alert's `runbook_url` is a section of `docs/runbooks.md`. `make alerts-check` runs the promtool tests, then lints and renders the chart.
- **Progress and workload views.** `GET /api/v1/tenders/{tender_id}/progress` serves a Tender's Deliverables with owner, due date, overdue flag, holder, step due date and Sections from the current generation, for a reader with standing on the Tender (a restricted Tender needs a view grant from the Tender ACL Service, and fails closed). `GET /api/v1/workload` serves the reader's own open tasks (listed by the Workflow Engine, mapped to Tenders through the read model; `503 WORKFLOW_ENGINE_UNAVAILABLE` while the engine is down) or, with `department_id`, a department's open tasks from the read model for its approvers, the Tender Admin and the Tenant Admin. The temporary `501` answer is removed with the last route that used it.
- **Analytics reports.** `GET /api/v1/analytics/{report}` serves the pipeline, hit-rate, awarded-value, bid-cost, outcome-reasons and competitors reports from the tenant's current generation, for a Tender Admin, a Tenant Admin or a Contracts member. A group, currency or breakdown entry under three Tenders is suppressed for every reader, restricted Tenders without a grant are left out, and `base_total=true` adds a total in the tenant's base currency. The Tender ACL Service and Catalog clients, and `platform_dependency_request_seconds` on every peer call, come with them.
- **Service skeleton (0.1.0).** Configuration per workload, the schema (read-model tables, `tenant_state`, a generation on every row, the roles `tr_migrator`, `tr_app`, `tr_worker`, `tr_system` and `tr_tenant_delete`, forced row-level security and the `claim_rebuild_requests` and `reporting_gauges` functions), the HTTP router with `/healthz`, `/readyz` and the gateway and mesh identity checks, problem responses, the service metrics, the peer health probe, and the four binaries `server`, `worker`, `jobs` and `migrate`. All six operations of `api/openapi.yaml` are listed in `NotBuilt` and answer 501 behind the identity chain. The consumers, the rebuild runner, the reports, the views, the tenant deletion and the inbox prune job are not built.
- **Repository tooling.** The image, the CI workflows and their guard scripts, the local and blackbox stacks with their Hurl, Schemathesis and WireMock suites, and the documentation and Claude Code guides. The workflows keep the job names of the other Tender services, so the required checks and the dependency scan are the same.

### Changed

- platform-events v2.7.0. `platform_dependency_request_seconds` is now the platform's shared histogram and keeps the 30 s bucket in every process; the other changes need nothing from the service.
- platform-gincommon v2.13.1. It changes only the library's strict JSON binding, which the service does not use, so nothing changes for a caller.
- platform-gincommon v2.13.0. The CronJobs push their metrics through the library, with the same job, grouping and POST semantics. A problem's `instance` is now the path as received, escapes kept, and the log entry of a classified 5xx names the Go types of its cause.

### Fixed

- **A restriction and an outcome applied at the same moment leave the outcome restricted.** Both take a lock on the Tender for their transaction, so neither misses the row the other has not yet committed.
- **A reassignment that arrives before the creation keeps the other holders and the lead.** `rm_task.replaced_user_ids` records who was replaced and by whom, so a creation or an open-task read applied later adds the other holders, and a lead it names passes to the replacement.
- **A passing database error no longer throws a rebuild away.** A failed lease extension or flip is retried as a page is.
- **Rows of failed generations are removed when a rebuild starts**, not only after one succeeds.
- **A rebuild request body over 4 KiB is refused with `400`** instead of being cut and accepted without its cutoff.
- **`x-departments` sent twice is refused with `401 IDENTITY_MISSING`**, as the other identity headers are.
- **A peer answer that breaks off while it is read counts as the peer being unavailable.** It is retried and the stale cache is used, where it answered `500` before.
- **The migration runs as a migration role that is no superuser.** It lends `tr_system` CREATE on the schema while it hands the two functions over, and grants `tr_tenant_delete` to `tr_app` only where the platform's role setup has not.
- **A first install can run its migration.** The migrator's ServiceAccount and the migration Job's NetworkPolicy are hooks ahead of the Job; `make helm-check` checks it.
- **The first security event and the first missing Catalog code alert.** The security event series start at 0, and `TenderReportingCatalogCodeMissing` also sees a code's series that first appears already counting.
- **A task and its Deliverable applied at the same moment are linked.** Every command of a Tender takes one advisory lock per Tender and generation before it writes, which also keeps a rebuild page and a live event of one Tender from deadlocking.
- **A long `REBUILD_LEASE_SECONDS` no longer restarts the worker.** A rebuild's retry wait ticks the liveness at least every 30 seconds, whatever the lease.
- **An older event no longer replaces a Deliverable's contributing departments.** On a row an abandonment created first, an older event fills `contributing_department_ids` only while the list is empty, as it does every other column.
- **A caller the mesh route does not admit now pages.** `TenderReportingCrossTenantViolation` reads `caller_not_admitted` beside `tenancy_violation` and names the event in its summary; the runbook gains the step for it.
- **Readiness holds no longer on a hung peer.** `/readyz` reports a peer that has not answered within the one-second deadline as unavailable, whether or not its ping honours the context.
