#!/usr/bin/env bash
# Enforces the platform events rule (LLD §5): this service consumes two queues through platform-events/v2 and
# publishes nothing, so there is no outbox, no publisher and no hand-built envelope, and each consumer seam sits in
# one place.
#
# Rules:
#   1. platform-events is imported only under internal/adapter/ and cmd/. internal/core and
#      internal/config never import it.
#   2. The outbox package is imported nowhere: the service publishes no event (LLD §1.2).
#   3. The inbox package is imported only by the shared PostgreSQL package
#      (internal/adapter/outbound/postgres/*.go), which applies the inbox migrations and holds the one inbox store,
#      and by cmd/worker, cmd/jobs (the prune CronJob) and cmd/migrate.
#   4. events.NewSNSPublisher and outbox.NewRunner are called nowhere. events.NewSQSConsumer and its variants are
#      called only in cmd/worker/.
#   5. events.InitMetrics (the platform-events metrics identity) is called only in cmd/internal/boot/.
#   6. No AWS SNS or SQS client import outside the places depguard allows (.golangci.yml): the SNS client nowhere,
#      the SQS client only in cmd/worker and internal/adapter/inbound/events.
#   7. No non-empty events.Envelope struct literal, and no hand-written SQL against processed_events (Go string
#      or sqlc query): the inbox is read and written by platform-events' inbox store only.
#
# Scope: cmd/ and internal/, production Go files (the sqlcgen packages and the port mocks excluded).
set -euo pipefail

python3 - <<'PYEOF'
import re
import sys
from pathlib import Path

ROOTS = ["cmd", "internal"]
PG_DIR = "internal/adapter/outbound/postgres/"
errors = []


def production_files():
    for root in ROOTS:
        for path in sorted(Path(root).rglob("*.go")):
            posix = path.as_posix()
            if posix.endswith("_test.go") or "/sqlcgen/" in posix or "/mocks/" in posix:
                continue
            yield posix, path.read_text(encoding="utf-8")


def shared_pg(posix):
    return posix.startswith(PG_DIR) and "/" not in posix[len(PG_DIR):]


def worker(posix):
    return posix.startswith("cmd/worker/")


def scan(pattern, message, allowed=lambda posix: False):
    regex = re.compile(pattern)
    for posix, text in production_files():
        if allowed(posix):
            continue
        for number, line in enumerate(text.splitlines(), 1):
            if line.strip().startswith("//"):
                continue
            if regex.search(line):
                errors.append(f"{posix}:{number}: {message}")


scan(r'"github\.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2',
     "imports platform-events outside internal/adapter/ and cmd/",
     lambda p: p.startswith("internal/adapter/") or p.startswith("cmd/"))
scan(r'"github\.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"',
     "imports platform-events' outbox package; this service publishes no event")
scan(r'"github\.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"',
     "imports platform-events' inbox package outside the shared PostgreSQL package, cmd/worker, cmd/jobs and cmd/migrate",
     lambda p: shared_pg(p) or worker(p) or p.startswith("cmd/jobs/") or p.startswith("cmd/migrate/"))
scan(r'\bevents\.NewSNSPublisher\s*\(|\boutbox\.NewRunner\s*\(',
     "publisher or outbox runner constructed; this service publishes no event")
scan(r'\bevents\.(NewSQSConsumer\w*|NewSQSBatchConsumer\w*)\s*\(',
     "consumer constructed outside cmd/worker",
     worker)
scan(r'\bevents\.InitMetrics\s*\(',
     "events metrics identity initialised outside cmd/internal/boot",
     lambda p: p.startswith("cmd/internal/boot/"))
scan(r'"github\.com/aws/aws-sdk-go(-v2)?/service/sns"',
     "AWS SNS client imported; this service publishes nothing")
scan(r'"github\.com/aws/aws-sdk-go(-v2)?/service/sqs"',
     "AWS SQS client outside cmd/worker and internal/adapter/inbound/events",
     lambda p: worker(p) or p.startswith("internal/adapter/inbound/events/"))
scan(r'\bevents\.Envelope(\[[^\]]*\])?\s*\{\s*[^}\s]',
     "events.Envelope struct literal; envelopes come only from platform-events")

INBOX_SQL_RE = re.compile(r'\b(from|into|update|join|delete\s+from|truncate)\s+(public\.)?processed_events\b',
                          re.IGNORECASE)
for posix, text in production_files():
    for m in re.finditer(r'`([^`]*)`', text, re.DOTALL):
        if INBOX_SQL_RE.search(m.group(1)):
            errors.append(f"{posix}:{text.count(chr(10), 0, m.start()) + 1}: "
                          "hand-written SQL against processed_events; use the inbox store")
for path in sorted(Path("db/queries").rglob("*.sql")):
    if INBOX_SQL_RE.search(path.read_text(encoding="utf-8")):
        errors.append(f"{path.as_posix()}: sqlc query against processed_events; use the inbox store")

if errors:
    for e in errors:
        print(f"::error::{e}")
    print(f"\n{len(errors)} violation(s). See .github/scripts/check-events-platform.sh for the rules.")
    sys.exit(1)

print("  ok  events: platform-events only in adapters and cmd/, no outbox or publisher, "
      "consumers only in the worker")
PYEOF
