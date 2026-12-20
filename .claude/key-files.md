# Key Files

The files that carry the critical logic of `tender-reporting`. [ARCHITECTURE.md](../ARCHITECTURE.md) has the layer model and the boundaries. Files for the rebuild runner, the reports and the views do not exist yet; this list names what is built.

- **`cmd/server/main.go`**: the API composition root. The router on `HTTP_PORT`, metrics on `METRICS_PORT`, the API pool, the drain-then-stop shutdown (LLD §8.1 item 3).
- **`cmd/worker/main.go`**: the worker composition root. The probes and metrics, the worker pool, the liveness that fails when a component has not ticked for 90 seconds. **`events.go`**: one consumer per queue with its dispatcher and inbox key (`tender_reporting`, `wf_reporting`). The rebuild runner is added here.
- **`internal/core/domain/readmodel/`**: the commands an event makes (`command.go`) and the decoding of the 14 lifecycle types and every other consumed event into them (`decode.go`).
- **`internal/core/service/ingest/ingest.go`**: the event transaction's rules: the tenant row under a key-share lock, first event of an unknown tenant, deleted tenant, restore cutoff, both generations, `last_applied_at`.
- **`internal/adapter/inbound/events/dispatcher.go`**: envelope checks, dead-lettering, unknown types and the inbox claim. **`internal/adapter/outbound/postgres/inbox.go`**: the claim in the event's transaction. **`internal/adapter/outbound/postgres/readmodel/store.go`**: writes each command; its SQL is `db/queries/readmodel/` (the sequence guards are in the `ON CONFLICT` clauses).
- **`cmd/jobs/main.go`**: the job table, one run per invocation. **`prune.go`**: the inbox prune, which deletes `processed_events` rows older than 8 days (LLD §7.1).
- **`cmd/migrate/main.go`**: the migration Job. It applies the service migrations, then the platform-events inbox migrations.
- **`cmd/internal/boot/boot.go`**: configuration load, the logger, telemetry and the HTTP library's configuration. **`cmd/internal/lifecycle/`**: start, graceful stop and the liveness heartbeats.
- **`internal/config/`**: every variable per workload (`config.go`), the environment reader (`env.go`) and the secret files (`secret.go`).
- **`internal/adapter/inbound/http/router.go`**: the observability and protected chains, the probes and route registration. **`routes.go`**: the route type, `BuiltRoutes()` and `NotBuilt`, the operations of the spec not built yet (all six). **`identity.go`**: the user and mesh caller identity checks and the tenant setting bound to the request context. **`problem.go`**: problem responses. **`health.go`**: `/healthz` and `/readyz`.
- **`internal/core/domain/errcode/`**: the error catalogue of LLD §4.8. **`identity/`**: the verified caller.
- **`internal/core/port/`**: the shared interfaces: `store.go` (the transactor and stores), `metrics.go`, `logger.go`, `clock.go`.
- **`internal/adapter/outbound/postgres/pool.go`**: every pool, built with `pgcommon.NewPool` and checked for its role (LLD §6.1 item 4). **`tx.go`**: the transaction runner with the retry settings. **`migrate.go`**: the migration runner. **`state/`**: the `tenant_state` queries, with their `sqlcgen/` from `make sqlc`.
- **`internal/adapter/outbound/peer/probe.go`**: the `/healthz` probe of a peer, reported on `/readyz`. **`metrics/metrics.go`**: the service collectors and the Pushgateway push.
- **`db/migrations/000001_initial.up.sql`**: the tables of LLD §3, the roles of §6.1, forced row-level security and the `claim_rebuild_requests` and `reporting_gauges` functions. **`db/queries/<package>/`**: the sqlc queries.
- **`api/openapi.yaml`**, **`api/asyncapi.yaml`**, **`api/embed.go`**: the contracts, copied from the design, and their embedding for the parity tests.
- **`docs/lld/tender_reporting_service.md`**: the design, copied whole. **`docs/runbooks.md`**: one heading per alert of LLD §7.4.
- **`.github/scripts/check-*.sh`**: the guard scans CI runs: platform libraries, database access, test rules, `go.mod`, doc headings and image pins. **`.claude/hooks/guard-invariants.sh`** blocks the same violations at edit time, apart from the test-file layout and host-clock rules.
- **`test/postgres/`**: schema, role, row-level security and pool tests. **`test/e2e/`**: the end-to-end harness over the built binaries.
- **`scripts/blackbox.sh`**: the blackbox stack that `test/hurl` and `test/schemathesis` call; **`test/stubs/`** holds its WireMock mappings for the four peers' `/healthz`. **`test/hurl/run.sh`** and **`coverage.py`** run the suite and count built operations; **`test/schemathesis/run.sh`** runs the built operations plus the probes in `probes.yaml`.
