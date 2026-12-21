# tender-reporting

The Tender Reporting Service is the reporting read side of the Tender subsystem. It builds a per-tenant read model from the Tender Service's events and the Workflow Engine's task events, rebuilds it from the Tender Service's reporting export and the engine's open-task read, and serves six analytics reports, a Tender's progress view and a person's or department's workload view, with restricted-Tender filtering and small-group suppression. It holds no source of truth, publishes no events and writes no audit trail. Its design is the Tender Reporting Service LLD in [docs/lld/tender_reporting_service.md](docs/lld/tender_reporting_service.md).

## Status

The skeleton is built: configuration, the schema and its roles, the HTTP router with its identity checks and problem responses, the probes, the metrics, the peer health probe, the four binaries and the CI.

Every operation of `api/openapi.yaml` is built: the three mesh operations, the six analytics reports behind `GET /api/v1/analytics/{report}`, a Tender's progress view and the workload views. `NotBuilt` in [internal/adapter/inbound/http/routes.go](internal/adapter/inbound/http/routes.go) is empty and stays as the list of operations still to build; the parity test fails until a spec operation is registered or listed there. The Hurl suite and Schemathesis read the list, so a route comes under test without another edit.

The consumers of `tender-reporting-q` and `wf-workflow-reporting-q` apply every consumed event to the read model, and the inbox prune job and the rebuild runner are built. The Helm chart (`deploy/helm/tender-reporting`), the alert rules with their promtool tests and the runbooks are built; `make alerts-check` checks the alert rules, and `make helm-check` (part of `make ci-local`) the chart and the runbook anchors.

## Quick start

```sh
make setup       # .env from .env-example, and the git hooks
make docker-up   # PostgreSQL, PgBouncer, Floci and the Pushgateway
make dev-secrets # secret files under .secrets/
make run         # migrate, then start the API
```

`/healthz` answers on `HTTP_PORT` (8082 locally), `/readyz` reports the database and, for information only, the four peers, and `/metrics` is on `METRICS_PORT`. `make help` lists every target.

## Private module access

The platform libraries are private modules of the organisation. Set `GOPRIVATE=github.com/BCBP-SOLUTIONS-FZC-LLC/*` and give git a token with read access to the organisation's repositories. `make image` reads the token from `GO_PRIVATE_TOKEN` or from `gh auth token`.

## Binaries

| Binary | Command | Role |
| :--- | :--- | :--- |
| `cmd/server` | `server` | The API on `HTTP_PORT` and the metrics on `METRICS_PORT` |
| `cmd/worker` | `worker` | The queue consumers, the rebuild runner, the probes and metrics |
| `cmd/jobs` | `jobs <name>` | One run of a CronJob. It exits `2` for an unknown name |
| `cmd/migrate` | `migrate` | The service migrations, then the platform-events inbox migrations, over a direct database connection |

## Project layout

| Path | Holds |
| :--- | :--- |
| `api/` | `openapi.yaml`, `asyncapi.yaml` and their embedding for the parity tests |
| `cmd/` | The four binaries; `cmd/internal/boot` is the shared start-up and telemetry, `cmd/internal/lifecycle` the start and graceful stop |
| `internal/config/` | Every variable per workload, and the secret files |
| `internal/core/` | The domain and the ports; imports no adapter |
| `internal/adapter/inbound/http/` | The router, the identity checks, request decoding and problem responses |
| `internal/adapter/outbound/` | PostgreSQL, the peer probe and the metrics |
| `db/` | `migrations/` and the sqlc `queries/` |
| `test/` | `postgres/`, `e2e/`, `hurl/`, `schemathesis/` and the WireMock `stubs/` |
| `scripts/` | The local stack, the blackbox stack and the secret generation |
| `docs/` | The LLD, the architecture notes, the observability notes and the runbooks |

## Configuration

Every variable is read in `internal/config` and listed with a local value in `.env-example`. A secret is a file named by a `*_FILE` variable.

| Group | Variables |
| :--- | :--- |
| Database | `DATABASE_URL_FILE` (API, `tr_app`), `WORKER_DATABASE_URL_FILE` (worker and jobs, `tr_worker`), `MIGRATION_DATABASE_URL_FILE` (`tr_migrator`) |
| Queues | `TENDER_QUEUE_URL`, `ENGINE_QUEUE_URL` |
| Peers | `TENDER_BASE_URL`, `ENGINE_BASE_URL`, `TENDER_ACL_BASE_URL`, `CATALOG_BASE_URL` |
| Mesh callers | `CALLER_GATEWAY`, `CALLER_OPERATOR`, `CALLER_METRICS_SCRAPER`, `CALLER_TENDER_DEPARTURE` |
| Rebuild | `REBUILD_LEASE_SECONDS`, `REBUILD_POLL_SECONDS`, `REBUILD_ENGINE_PAGE_TIMEOUT` |
| Process | `SHUTDOWN_GRACE` and the process, telemetry and port variables listed in `.env-example` |

## Local stack

`docker-compose.yml` starts PostgreSQL (5444), PgBouncer (6444), Floci (4570, SQS, with the queues `tender-reporting-q` and `wf-workflow-reporting-q` and their dead-letter queues) and the Pushgateway (9094). Every image is pinned by tag and digest in `.docker-digests`.

## Testing

| Tier | Command | Needs | Covers |
| :--- | :--- | :--- | :--- |
| Unit | `make test-unit` | Nothing | Every package beside its source file |
| Database | `make test-postgres` | Docker | Schema, roles, row-level security and the pools |
| End to end | `make test-e2e` | Docker | The built binaries against PostgreSQL |
| Hurl | `make hurl` | The blackbox stack | The probes; each built route's main path and refusals |
| Schemathesis | `make schemathesis` | The blackbox stack | The probe routes; the built operations of `api/openapi.yaml` |
| Stability | `make test-stable` | Docker | The tests changed since `origin/main`, five times, `-race` on unit packages |

`make blackbox` starts the stack: the compose dependencies on their own ports, WireMock for the four peers from `test/stubs`, and the server binary on the host. `make blackbox-down` stops it. `make check` is the commit gate, `make ci` the CI gate, and `make ci-local` adds the end-to-end tier, Hurl, Schemathesis, the metrics lint and the image scan and smoke test.

## Image

The Dockerfile builds the four binaries into one distroless static image. `make image` builds it, `make image-scan` runs Trivy and `make image-smoke` checks its size and that each binary starts.

## CI

`.github/workflows/ci.yml` calls `validate-test.yml`, `validate-quality.yml` and `validate-dependencies.yml`. `release.yml` publishes a tagged image. The required checks and the dependency scan are the same set as the other Tender services'.

## Further reading

[ARCHITECTURE.md](ARCHITECTURE.md), [CONTRIBUTING.md](CONTRIBUTING.md), [VERSIONING.md](VERSIONING.md), [docs/runbooks.md](docs/runbooks.md) and [docs/observability/README.md](docs/observability/README.md).
