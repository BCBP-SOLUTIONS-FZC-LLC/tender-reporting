# Architecture

The Tender Reporting Service is one Go module with four binaries. Its design is the Tender Reporting Service LLD ([docs/lld/tender_reporting_service.md](../lld/tender_reporting_service.md); the version is in its header). The package layout and its rules are in [ARCHITECTURE.md](../../ARCHITECTURE.md). This page adds the workloads of LLD §7.1 and the pools of LLD §6.1.

## Workloads

| Workload | Kubernetes object | Binary | Database login | Runs |
| :--- | :--- | :--- | :--- | :--- |
| API | Deployment `tender-reporting`, 2 to 6 replicas | `cmd/server` | `tr_app`; the deletion route switches to `tr_tenant_delete` with `SET LOCAL ROLE` | The three user routes and the three mesh routes under `/api/v1`, probes, metrics on a separate port |
| Worker | Deployment `tender-reporting-worker`, 2 to 8 replicas | `cmd/worker` | `tr_worker` | The consumers of `tender-reporting-q` and `wf-workflow-reporting-q`; the rebuild runner, which claims requested tenants through `claim_rebuild_requests` |
| Inbox prune | CronJob `tender-reporting-inbox-prune`, daily 03:30 UTC | `cmd/jobs inbox-prune` | `tr_worker` | Deletes `processed_events` rows older than 8 days |
| Migration | Helm pre-install and pre-upgrade hook Job | `cmd/migrate` | `tr_migrator` | The service migrations, then the platform-events inbox migrations |

- Each pool checks at start that its connected role is the role it expects, and the process stops otherwise (LLD §6.1 item 4).
- The two `SECURITY DEFINER` functions, `claim_rebuild_requests` and `reporting_gauges`, are owned by `tr_system`.
- The service publishes no event and keeps no outbox, audit trail or encrypted field.

## Peers

| Peer | Direction | Used for |
| :--- | :--- | :--- |
| Gateway | Inbound | The three user routes, with the identity headers |
| Tender Service | Both | Events on `tender-reporting-q`, the reporting export, and the deletion call of its departure job |
| Workflow Engine | Both | Events on `wf-workflow-reporting-q`, the task list and the open-task read |
| Tender ACL Service | Outbound | TAC-5 batch grant checks |
| Catalog | Outbound | The department read for `TENDER_BD` and `CONTRACTS` |
| Operator tooling | Inbound | The rebuild routes |

## Layers

```
internal/core/domain/<package>/     entities, error codes
internal/core/port/                 interfaces the core needs
internal/core/service/<package>/    use cases (ingest, rebuild, report, tenant)
internal/adapter/inbound/http/      handlers
internal/adapter/inbound/events/    queue consumers (not built yet)
internal/adapter/outbound/<name>/   adapters, with sqlc output in postgres/<package>/sqlcgen/
```

Dependencies point inward: an adapter depends on ports and the domain, a service on ports and the domain, and the domain on nothing in the project. `cmd/` wires the adapters into the services.

## Routes not built

`NotBuilt` in `internal/adapter/inbound/http/routes.go` lists the operations of `api/openapi.yaml` that have no handler yet. The list is empty, every operation being built. A route listed there answers 501 behind the identity chain. A test checks that every spec operation is either built or listed, and that no built route is also listed. The Hurl coverage count and the Schemathesis run take their operations from the same list.

## Shared packages

| Package | Holds |
| :--- | :--- |
| `internal/config` | Every variable per workload; secrets read from mounted files |
| `internal/core/domain/errcode` | The error catalogue of LLD §4.8 |
| `internal/adapter/inbound/http` | The router, the identity checks, problem responses, probes and route registration |
| `internal/adapter/outbound/postgres` | The pools with their role check, the transaction runner and the migrations |
| `internal/adapter/outbound/metrics` | The service collectors |
| `cmd/internal/boot`, `cmd/internal/lifecycle` | Start-up, telemetry and the drain-then-stop shutdown |
