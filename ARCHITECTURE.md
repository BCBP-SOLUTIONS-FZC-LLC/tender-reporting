# Architecture

The Tender Reporting Service is one Go module with four binaries. It is the reporting read side of the Tender subsystem and holds no source of truth. Its design is the Tender Reporting Service LLD (`docs/lld/tender_reporting_service.md`; the version is in its header).

## Binaries

| Binary | Runs as | Does |
| :--- | :--- | :--- |
| `cmd/server` | `tender-reporting` Deployment | The HTTP API under `/api/v1` and `/api/v1/internal`, the probes, and metrics on a separate port |
| `cmd/worker` | `tender-reporting-worker` Deployment | The probes and metrics, and the consumers of the two queues. The rebuild runner runs here: it reads the Tender Service's export and the engine's open tasks |
| `cmd/jobs` | CronJob | Runs one named job and exits. The inbox prune is built |
| `cmd/migrate` | The pre-upgrade Job | Applies the service migrations, then the platform-events inbox migrations |

## Read model

The read model is a per-tenant copy of what the reports and views read. Every row carries a generation, and a reader reads the tenant's current generation only. A rebuild fills a new generation from the Tender Service's export and the Workflow Engine's open-task read, and a flip makes it current (LLD §2.3). `tenant_state` holds the generations, the rebuild lease and the deletion marker.

## Layers

The service is one module in the hexagonal layout.

```
internal/core/domain/<package>/     entities, error codes
internal/core/port/                 the interfaces the core needs from its adapters
internal/core/service/<package>/    use cases (ingest built)
internal/adapter/inbound/http/      the router, identity, request decoding, problem responses
internal/adapter/inbound/events/    the dispatchers of the queue consumers
internal/adapter/outbound/<name>/   PostgreSQL, the peers, the metrics
```

Dependencies point inward: an adapter depends on ports and the domain, a service on ports and the domain, and the domain on nothing in the project. `cmd/` wires the adapters into the services.

- `internal/core` imports no adapter and no `cmd`.
- An adapter package imports only its own `sqlcgen` package.
- A package of the PostgreSQL adapter may depend on the shared PostgreSQL package and the ports.

`.go-arch-lint.yml` enforces these boundaries (`make arch-lint`).

## Shared packages

| Package | Holds |
| :--- | :--- |
| `internal/config` | Every variable per workload; secrets are read from mounted files |
| `internal/core/domain/errcode` | The error catalogue of LLD §4.8 |
| `internal/adapter/inbound/http` | The router, the identity middleware, problem responses (RFC 9457), probes and route registration. `NotBuilt` lists the operations of the spec not built yet; the progress and workload routes are listed |
| `internal/core/domain/report` | The six reports built from aggregates: the request and its validation, suppression below three Tenders, money per currency, the base total and each report's groups |
| `internal/core/service/report` | The reader's standing, the tenant gate, the restricted-Tender grants and the dispatch to the report builders |
| `internal/adapter/outbound/postgres` | The pools with the start-up check of each pool's role, the transaction runner and the migration runner. `postgres/report` holds the report aggregates |
| `internal/adapter/outbound/peer` | The `/healthz` probe of each peer and the JSON client of the system-caller reads, which records `platform_dependency_request_seconds` |
| `internal/adapter/outbound/tenderacl`, `catalog` | The Tender ACL Service's batch grant check, and the Catalog's department read with its in-process cache |
| `internal/adapter/outbound/metrics` | The service collectors and the Pushgateway push |
| `cmd/internal/boot`, `cmd/internal/lifecycle` | Start-up, telemetry and the drain-then-stop shutdown |

## Tests

| Tier | Make target | Needs |
| :--- | :--- | :--- |
| Unit | `make test-unit` | Nothing |
| Database | `make test-postgres` | Docker. Starts PostgreSQL through testcontainers |
| End to end | `make test-e2e` | Docker. Builds the binaries and runs them against PostgreSQL |
| Hurl and Schemathesis | `make hurl`, `make schemathesis` | The blackbox stack of `make blackbox` |

`make ci` runs the full gate, including 95% coverage per package.
