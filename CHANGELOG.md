# Changelog

All notable changes are listed here, newest first. Versions follow `VERSIONING.md`.

## Unreleased

### Added

- **Analytics reports.** `GET /api/v1/analytics/{report}` serves the pipeline, hit-rate, awarded-value, bid-cost, outcome-reasons and competitors reports from the tenant's current generation, for a Tender Admin, a Tenant Admin or a Contracts member. A group, currency or breakdown entry under three Tenders is suppressed for every reader, restricted Tenders without a grant are left out, and `base_total=true` adds a total in the tenant's base currency. The Tender ACL Service and Catalog clients, and `platform_dependency_request_seconds` on every peer call, come with them.
- **Service skeleton (0.1.0).** Configuration per workload, the schema (read-model tables, `tenant_state`, a generation on every row, the roles `tr_migrator`, `tr_app`, `tr_worker`, `tr_system` and `tr_tenant_delete`, forced row-level security and the `claim_rebuild_requests` and `reporting_gauges` functions), the HTTP router with `/healthz`, `/readyz` and the gateway and mesh identity checks, problem responses, the service metrics, the peer health probe, and the four binaries `server`, `worker`, `jobs` and `migrate`. All six operations of `api/openapi.yaml` are listed in `NotBuilt` and answer 501 behind the identity chain. The consumers, the rebuild runner, the reports, the views, the tenant deletion and the inbox prune job are not built.
- **Repository tooling.** The image, the CI workflows and their guard scripts, the local and blackbox stacks with their Hurl, Schemathesis and WireMock suites, and the documentation and Claude Code guides. The workflows keep the job names of the other Tender services, so the required checks and the dependency scan are the same. The Helm chart and the alert rules are not built yet.
