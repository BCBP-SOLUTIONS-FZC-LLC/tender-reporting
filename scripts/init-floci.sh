#!/usr/bin/env bash
# Floci ready-hook: provisions the Tender Reporting Service's local queues (LLD §5, §7.1). Runs on container start
# through the volume mount to /etc/floci/init/ready.d/. In real environments infrastructure code provisions all of this;
# the service never creates any of it, and the topic subscriptions that feed the queues are not reproduced locally: a
# local run sends messages straight to the queues.
#
# Creates:
#   Queue          tender-reporting-q, with tender-reporting-q-dlq as its dead-letter queue
#   Queue          wf-workflow-reporting-q, with wf-workflow-reporting-q-dlq as its dead-letter queue
#   Sentinel queue floci-init-done, created last; the compose healthcheck waits for it
set -euo pipefail

AWS_REGION=ap-south-1
AWS_ACCOUNT=000000000000
MAX_RECEIVES=5
DLQ_RETENTION_SECONDS=345600   # 4 days

# The compat image's AWS CLI defaults to us-east-1; Floci isolates regions.
export AWS_DEFAULT_REGION="$AWS_REGION"
export AWS_REGION="$AWS_REGION"

queue_arn() { printf 'arn:aws:sqs:%s:%s:%s' "$AWS_REGION" "$AWS_ACCOUNT" "$1"; }

# create_queue_with_dlq <queue>: <queue>-dlq (4-day retention), then <queue> with a redrive policy to it after five
# receives.
create_queue_with_dlq() {
  local queue="$1" dlq="${1}-dlq" attrs
  aws sqs create-queue --queue-name "$dlq" \
    --attributes "MessageRetentionPeriod=${DLQ_RETENTION_SECONDS}" >/dev/null
  attrs=$(mktemp)
  cat > "$attrs" <<EOF
{
  "RedrivePolicy": "{\"deadLetterTargetArn\":\"$(queue_arn "$dlq")\",\"maxReceiveCount\":\"${MAX_RECEIVES}\"}"
}
EOF
  aws sqs create-queue --queue-name "$queue" --attributes "file://$attrs" >/dev/null
  rm -f "$attrs"
}

create_queue_with_dlq tender-reporting-q
create_queue_with_dlq wf-workflow-reporting-q

# ── Sentinel ────────────────────────────────────────────────────────────
aws sqs create-queue --queue-name floci-init-done >/dev/null

echo "Floci init complete: queues tender-reporting-q and wf-workflow-reporting-q with their dead-letter queues."
