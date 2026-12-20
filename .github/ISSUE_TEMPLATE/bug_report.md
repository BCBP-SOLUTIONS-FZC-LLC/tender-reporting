---
name: Bug report
about: Report a defect in tender-reporting (an HTTP route, a consumer, the rebuild, a CronJob, the database, CI)
title: '[BUG] '
labels: bug
assignees: ''
---

## Description

The defect.

## Service version

`github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting`: tag or commit SHA.

## Environment

- [ ] Local (`make run` against `make docker-up`)
- [ ] Dev
- [ ] Staging
- [ ] Production

## Affected area

- [ ] User route under `/api/v1`
- [ ] Internal route under `/api/v1/internal`
- [ ] Worker: a queue consumer or the rebuild runner
- [ ] CronJob (`cmd/jobs <name>`)
- [ ] Migration (`cmd/migrate`) or row-level security
- [ ] CI or the Helm chart

## Area of the read model

Reports, progress view, workload view, the rebuild, or restricted-Tender filtering.

## Steps to reproduce

1.
2.
3.

## Expected behaviour

What should happen, with the LLD section that says so.

## Actual behaviour

What happened: the status, the problem body's `errorCode`, log lines and the `trace_id`. Leave out a reader's report figures.

```
log output or problem body
```

## Additional context

PostgreSQL or PgBouncer settings, queue depth, related issues.
