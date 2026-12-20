---
name: Feature request
about: Propose a route, an event handler, a job or a behaviour of tender-reporting
title: '[FEAT] '
labels: enhancement
assignees: ''
---

## Problem

The problem, and who meets it: the frontend, a peer service, an operator.

## Proposed change

The route, event handler or behaviour, and the LLD section it belongs to (`docs/lld/tender_reporting_service.md` §...). A change the LLD does not describe needs a design change first.

```yaml
# a path or a field of api/openapi.yaml, or a message of api/asyncapi.yaml
```

## Affected areas

- [ ] Read model: a table, a generation or the rebuild
- [ ] Reports, progress view or workload view
- [ ] Consumers of `tender.events` or the workflow engine events
- [ ] Contract: `api/openapi.yaml` or `api/asyncapi.yaml`
- [ ] Database: a schema change
- [ ] CronJob
- [ ] Chart or alert rules

## Design constraints

- Does a new table hold tenant data, and so need row-level security on `app.tenant_id`?
- Does the change touch what a reader of a restricted Tender may see?
- Does it call a peer, and so need its call outside the transaction?
- Does it change the rebuild, and so keep the current generation serving until the new one is complete?

## Alternatives considered

Other approaches, and why they were set aside.

## Acceptance criteria

- [ ]
- [ ]
- [ ]
