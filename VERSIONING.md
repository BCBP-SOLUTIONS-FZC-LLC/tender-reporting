# Versioning

The service follows semantic versioning on its published contracts: `api/openapi.yaml` and `api/asyncapi.yaml`.

| Change | Version part |
| :--- | :--- |
| A route, field or consumed event removed or changed incompatibly | Major |
| A route, optional field, consumed event type or error code added | Minor |
| A fix with no contract change | Patch |

Rules:

- A route that leaves `NotBuilt` adds an operation the contract already holds. It is a minor version.
- From the first deployed release, a schema migration is always additive within a major version. A column is dropped only after a release that no longer reads it.
- A consumer accepts unknown fields, and acknowledges and ignores an event type it does not list (LLD §5.1 item 1).
- A new required environment variable is a breaking change for an operator and is listed under `Operator action required` in `CHANGELOG.md`.
- Release tags are `vMAJOR.MINOR.PATCH`. `CHANGELOG.md` lists each release.
