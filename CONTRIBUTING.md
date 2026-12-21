# Contributing

## Prerequisites

| Tool | Version | Used by |
| :--- | :--- | :--- |
| Go | 1.27.5 (the `go` directive of `go.mod`) | Every build and test |
| Docker | Recent, with Compose | `make docker-up`, the database and end-to-end tests, the blackbox stack, `make image` |
| sqlc | 1.31.1 | `make sqlc`, `make sqlc-check` |
| promtool, helm, kubeconform | Prometheus 3.x, Helm 3.16, kubeconform 0.6 | `make alerts-check`, `make helm-check` (the script installs helm and kubeconform with `go install` when they are missing) |
| hurl, uv | Recent | `make hurl`, `make schemathesis` (Schemathesis runs through `uvx`) |
| A token with read access to the organisation's private repositories | | The platform libraries ([README](README.md#private-module-access)) |

`golangci-lint` and `mockgen` run as Go tool dependencies (`go tool ...`), so `go.mod` pins their versions.

## Development setup

```sh
make setup       # .env from .env-example, and the git hooks
make docker-up   # local dependencies
make dev-secrets # secret files under .secrets/
make run         # migrate, then start the API
```

The pre-commit hook runs `fmt-check`, `vet` and `lint`. The pre-push hook runs `platform-guards`, `test-unit` and `arch-lint`.

## Project layout

The layout is in [README.md](README.md#project-layout), and the layers and boundaries are in [ARCHITECTURE.md](ARCHITECTURE.md) and [docs/architecture/README.md](docs/architecture/README.md).

## Extending the service

### Design first

Every change implements a section of the LLD ([docs/lld/tender_reporting_service.md](docs/lld/tender_reporting_service.md)). The LLD is not edited by hand here: a design change comes as a new LLD version. When the LLD is silent or contradicts itself, raise the question with the design owners and note the choice the code makes in the pull request.

### A route

1. Find the operation in `api/openapi.yaml`, with its method, path, schemas and statuses.
2. Write the handler in `internal/adapter/inbound/http/`, with the shared helpers of that package.
3. Write the use case in `internal/core/service/`. A read runs in one repeatable-read transaction on the tenant's current generation (LLD §4.3). A peer call runs outside every transaction.
4. Register the route in `BuiltRoutes()` with, for an internal route, its callers, and remove its operation from `NotBuilt` in `routes.go`. A test fails while an operation is both built and listed, or neither.
5. Add a Hurl file for its main path and refusals (below), a stub for each peer it calls, and look at `make schemathesis`, which now fuzzes the operation.

### An error code

Error codes come from LLD §4.8. A new code is added to the LLD first, then to `internal/core/domain/errcode` and to the `errorCode` values of `api/openapi.yaml`.

### A consumed event

1. The event type is a message of the matching stream in `api/asyncapi.yaml`.
2. The handler runs in one transaction that claims the envelope id in the inbox, reads `tenant_state` with a shared lock and applies the event under the ordering rules of LLD §2.2 (LLD §5.1).
3. Consumers are built in `internal/adapter/inbound/events` and wired in `cmd/worker`; they use `platform-events` only.

### A migration or a query

1. Until the first deployment, change `000001_initial.up.sql` and its `.down.sql` in `db/migrations/`, and recreate the local database (`docker compose down -v`). From the first deployment on, add the next numbered pair `NNNNNN_<name>.up.sql` and `.down.sql`; a migration already on `main` is then never edited.
2. A tenant-scoped table carries its generation, and enables and forces row-level security on `app.tenant_id` (LLD §3, §6.1).
3. Put queries in `db/queries/<package>/` and run `make sqlc`. Commit the regenerated `sqlcgen` package.
4. Add a test in `test/postgres` for the policy, function or query.

### A port

Add the interface to `internal/core/port/`, implement it in an adapter, and run `make mocks`. Commit the regenerated mocks.

### A peer client

An outbound client records `platform_dependency_request_seconds` with its `dependency` value (`tender-service`, `workflow-engine`, `tender-acl` or `catalog`), propagates the trace context and sets the identity headers the peer expects. Its calls run outside every transaction.

### A metric or an alert

A metric is built in `internal/adapter/outbound/metrics` with a gincommon constructor and listed in `docs/observability/README.md`. An alert is added to the rule file in `deploy/helm/tender-reporting/files/`, with its promtool test, and listed in `docs/runbooks.md`.

### A CronJob

A CronJob is a command of `cmd/jobs` and an entry under `cronjobs` in the chart's values. Its run reports through `port.Metrics`, so the staleness alert sees it.

### A Hurl file, a stub and a Schemathesis finding

- **Hurl.** Add `test/hurl/<area>/<name>.hurl`. `test/hurl/run.sh` runs every `*.hurl` file under `test/hurl`. `make hurl-coverage` lists the built operations the suite does not call.
- **Stub.** Add a JSON file with a `mappings` list under `test/stubs/<peer>/`. Request paths start with the peer's prefix (`/tender-service`, `/workflow-engine`, `/tender-acl`, `/catalog`). Use synthetic ids only.
- **Schemathesis finding.** A server error or a schema violation is fixed in the code. A difference between the code and the spec or the LLD is raised with the design owners, then recorded: run `bash test/schemathesis/run.sh --baseline-update`, add the reason to `REASONS` in `test/schemathesis/annotate.py` under the key `(operation, check, signature)`, and run `python3 test/schemathesis/annotate.py`. A change to what a check sees goes in `schemathesis.toml`.

## Testing requirements

- Tests come first.
- Unit tests sit beside the code and need no Docker (`make test-unit`).
- A test file is named after the one source file it tests, in the same package: `write.go` → `write_test.go`. No names from work items or tickets, no `_internal_test` split, and no test file without a matching source file.
- A database test file is named `test/postgres/<source>_integration_test.go` after the source file it exercises.
- An end-to-end test file is named `test/e2e/<source>_e2e_test.go`, with the `e2e` tag (`make test-e2e`). It drives the built binaries; peers are fakes in the test.
- Database behaviour, row-level security and functions are tested in `test/postgres` with the `integration` tag (`make test-postgres`).
- Every package under `internal/` holds 95% coverage, generated code and mocks excepted. `make test-ci` then `make cover-check-pkg` checks it. The threshold is not lowered.
- A test runs clean under the race detector.
- A test is deterministic: no `time.Sleep`, no `os.Setenv` (use `t.Setenv`), no fixed port, no assertion that compares the host clock with a time the database or another clock set, and no assertion that depends on map order. `check-test-rules.sh` scans for the first four.
- A new or changed test passes five repeats, with the race detector for a unit test. `make test-stable` repeats the changed Test functions since `origin/main`; it runs on its own, once after a large piece of work, and neither `make ci-local` nor CI runs it.

## Linting

| Check | Command |
| :--- | :--- |
| Format | `make fmt-check` (`make fmt` to fix) |
| Vet, with and without the test tags | `make vet` |
| golangci-lint, with and without the test tags | `make lint` |
| Layers | `make arch-lint` |
| Query code drift | `make sqlc-check` |
| Mock drift | `make mocks-check` |
| Vulnerabilities | `make vuln-check` |
| Alert rules | `make alerts-check` |
| Chart and runbook anchors (local only) | `make helm-check` |
| Metrics | `make metrics-lint` |
| Workflows | `make lint-workflows` |

## Guardrails and forbidden patterns

CI's quality job runs these scans directly. Each prints the file and line of a violation.

| Script | Forbids |
| :--- | :--- |
| `.github/scripts/check-database-access.sh` | `database/sql` and other drivers; pgx or pgcommon outside the PostgreSQL adapter and `cmd/`; pools outside `pool.go`; transactions outside `tx.go`; migrations outside `migrate.go`; a database role named outside the adapter and `cmd/` |
| `.github/scripts/check-events-platform.sh` | `platform-events` in `internal/core`; the outbox package anywhere; the inbox package outside the shared PostgreSQL package, `cmd/worker`, `cmd/jobs` and `cmd/migrate`; the SNS client anywhere; the SQS client outside `cmd/worker` and `internal/adapter/inbound/events`; a hand-built envelope |
| `.github/scripts/check-metric-naming.sh` | `prometheus.New*` outside the metrics adapter; service metric names, suffixes and labels outside the rules of the observability page |
| `.github/scripts/check-test-rules.sh` | In a `*_test.go` file: `time.Sleep`; `os.Setenv`, `os.Unsetenv`, `os.Clearenv`; a fixed port in a listen or dial address; an assertion that compares a value with `time.Now()`, `time.Since` or `time.Until`; a test file with no source file of its name |
| `.github/scripts/check-go-mod.sh` | A `replace` directive in `go.mod` |
| `.github/scripts/check-doc-headings.sh` | A heading under `docs/` that ends with `?` or starts with What, When, How, Who, Why or Which |
| `.github/scripts/check-image-pins.sh` | A Dockerfile `FROM`, compose `image:` or testcontainers image without an exact tag and digest, or missing from `.docker-digests` |

`make platform-guards` runs all of them. Each script lists its limits in its header.

Also forbidden, and caught by `.golangci.yml`, `.go-arch-lint.yml` or the quality job:

- any logger other than the platform one;
- a session-level `SET app.tenant_id`;
- in a test, `time.Sleep`, `os.Unsetenv`, `os.Clearenv` (`forbidigo`) and `os.Setenv` (`usetesting`);
- an unpinned `FROM` in the Dockerfile.

`.claude/hooks/guard-invariants.sh` blocks the same patterns when Claude Code edits a file, apart from the test-file layout and host-clock rules, which need the whole tree.

## Documentation update checklist

| Change | Update |
| :--- | :--- |
| Route | `api/openapi.yaml`, `NotBuilt`, the Hurl suite and its stubs, `CHANGELOG.md`, the Status section of the README |
| Error code | LLD §4.8 through the design owners, `errcode`, `api/openapi.yaml` |
| Consumed event | `api/asyncapi.yaml`, `CHANGELOG.md`, the Status section of the README |
| Environment variable | `internal/config`, `.env-example`, the Helm values, the README variable groups |
| Migration | `CHANGELOG.md` |
| Metric | `docs/observability/README.md` |
| Alert | The rule files in `deploy/helm/tender-reporting/files/`, `docs/runbooks.md` |
| Package or binary | `ARCHITECTURE.md`, `docs/architecture/README.md`, `.claude/key-files.md` |
| Makefile target | `make help`, the README tables |
| Job | `cmd/jobs`, the chart, `docs/architecture/README.md`, and the README Status section when a missing command is built |
| Convention | This file, `.claude/CLAUDE.md` |

## Branch naming

`<type>/<short-description>`, with the types of the commit style below: `feat/rebuild-runner`, `fix/generation-flip`. One work item per branch.

## Pull request checklist

The [pull request template](.github/pull_request_template.md) holds the checklist. In short:

- `make check` passes, and `make test-postgres` when the database is involved;
- the platform guards pass;
- `CHANGELOG.md` has an entry under `Unreleased` for a change under `cmd/`, `internal/`, `db/`, `api/` or `deploy/` (the quality job enforces it).

## Commit style

[Conventional Commits](https://www.conventionalcommits.org/): `<type>(<scope>): <summary>`, for example `feat(rebuild): claim a requested tenant` or `fix(db): force row-level security on a table`. The scope is a feature area, `db`, `http`, `config`, `ci`, `chart` or `docs`.

## Releases and deployment

- A release is a tag `vMAJOR.MINOR.PATCH` on `main`, chosen under [VERSIONING.md](VERSIONING.md).
- Before tagging, move the `Unreleased` entries of `CHANGELOG.md` under a heading for the version. The release fails when the tag has no section.
- The release workflow runs both validation workflows, then pushes, scans, signs and attests the image and creates the GitHub Release.
- Deployment is a Helm chart in `deploy/helm/tender-reporting`, described in LLD §8. `make helm-check` lints it, renders it for every environment and validates the manifests; it runs in `make ci-local`, not in CI.
