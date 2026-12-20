## Description

The change, and the LLD section it implements (`docs/lld/tender_reporting_service.md` §...).

---

## Type of change

- [ ] Bug fix
- [ ] New feature (a route, an event handler or a job)
- [ ] Refactor
- [ ] Documentation
- [ ] Test
- [ ] Breaking contract change (`api/openapi.yaml` or `api/asyncapi.yaml`)
- [ ] Schema change (`db/migrations/`)
- [ ] Copy of a design document (the LLD, the specs or the alert rules)

---

## Testing

- [ ] Unit tests added or updated beside the code (`make test-unit`)
- [ ] Database tests added or updated for a query, a role grant, a function or a row-level security policy (`make test-postgres`)
- [ ] A route has its main path and refusals in `test/hurl` and a WireMock mapping for each peer it calls in `test/stubs`
- [ ] `make test-ci` passes (the race detector on unit packages), and `make cover-check-pkg` holds every package at 95%
- [ ] A new or changed test passes `make test-stable` (five runs)

---

## Checklist

### Code quality

- [ ] `make check` passes: format, vet, lint, architecture lint, guards, sqlc drift, mock drift and unit tests
- [ ] The platform guards pass: `.github/scripts/check-database-access.sh`, `check-events-platform.sh`, `check-metric-naming.sh`, `check-test-rules.sh`, `check-go-mod.sh`, `check-doc-headings.sh` and `check-image-pins.sh` (`make platform-guards`)
- [ ] Layers import only what `.go-arch-lint.yml` allows (`make arch-lint`)
- [ ] No debug logging, commented-out code, secret or connection string

### Code generation

- [ ] `make sqlc` re-run after a change to `db/queries/` or `db/migrations/`, and the `sqlcgen` output committed
- [ ] `make mocks` re-run after a change to `internal/core/port/`, and the mocks committed

### Database and migrations

- [ ] No migration in this change
- OR:
- [ ] The schema change is in `db/migrations/000001_initial.up.sql` and its `.down.sql` while nothing is deployed, or a new numbered pair after the first deployment
- [ ] A new tenant table enables and forces row-level security on `app.tenant_id`, with a test in `test/postgres`

### Transactions and events

- [ ] No peer call inside a transaction; a deadlock re-runs the transaction function whole
- [ ] A consumer applies an event and records it in the inbox in one transaction
- [ ] The service publishes nothing; no AWS SNS client, and the SQS client only in `cmd/worker`

### Contracts and documents

- [ ] A route change matches `api/openapi.yaml`, and an event change matches `api/asyncapi.yaml`; the parity tests pass
- [ ] A route that leaves `NotBuilt` in `internal/adapter/inbound/http/routes.go` is now under the Hurl suite and Schemathesis
- [ ] A new metric is listed in `docs/observability/README.md`, and a new alert in `docs/runbooks.md`
- [ ] `CHANGELOG.md` has an entry under `Unreleased`
- [ ] README, CONTRIBUTING and `.claude/` updated when the change affects what they describe

---

## Related issue

Closes #<issue-id>

---

## Deployment notes

New environment variables, migrations, Helm values, and which workloads the change affects (API, worker, the inbox prune CronJob, the migration Job).
