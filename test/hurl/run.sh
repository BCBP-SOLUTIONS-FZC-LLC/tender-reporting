#!/usr/bin/env bash
# Runs the Hurl suite against the blackbox stack (make blackbox).
#
# 1. Writes build/hurl/vars.env: the stack's URLs, a fresh tenant and user per run, and the mesh identities of the
#    callers. A request signs in at the moment it is sent (x-auth-time: {{newDate}}), so a run longer than any
#    freshness limit stays fresh; only the stale and future sign-in times are fixed per run.
#    The list of operations still to build is NotBuilt in internal/adapter/inbound/http/routes.go.
# 2. Runs setup/*.hurl one by one, if the folder exists, and appends every capture to vars.env, as Hurl shares
#    captures only within one file.
# 3. Runs every other file under test/hurl in test mode, in parallel; each file owns its tenant. One JUnit report
#    covers both steps.
set -euo pipefail

cd "$(dirname "$0")/../.."

OUT="${HURL_REPORT_DIR:-build/hurl}"
JOBS="${HURL_JOBS:-4}"
VARS="$OUT/vars.env"
JUNIT="$OUT/junit.xml"

uuid() { uuidgen | tr '[:upper:]' '[:lower:]'; }

mkdir -p "$OUT"
rm -f "$JUNIT" "$VARS"

now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
stale=$(date -u -v-1d +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '1 day ago' +%Y-%m-%dT%H:%M:%SZ)
future=$(date -u -v+1H +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '1 hour' +%Y-%m-%dT%H:%M:%SZ)


cat > "$VARS" <<EOF
base_url=${BLACKBOX_URL:-http://localhost:38080}
metrics_url=http://localhost:${BLACKBOX_METRICS_PORT:-39090}
floci_url=http://localhost:${BLACKBOX_FLOCI_PORT:-34570}
wiremock_url=http://localhost:${BLACKBOX_WIREMOCK_PORT:-38090}
tenant=$(uuid)
other_tenant=$(uuid)
report_tenant=$(uuid)
report_deleted_tenant=$(uuid)
seeded_tenant=0198c0a2-0000-7000-8000-00000000a001
seeded_tender=0198c0a2-0000-7000-8000-00000000b001
restricted_tender=0198c0a2-0000-7000-8000-00000000a002
seeded_deliverable=0198c0a2-0000-7000-8000-00000000e001
seeded_task=0198c0a2-0000-7000-8000-00000000a101
seeded_holder=0198c0a2-0000-7000-8000-00000000a201
contracts_department=0198c0a2-0000-7000-8000-0000000000c1
tender_bd_department=0198c0a2-0000-7000-8000-0000000000c2
other_department=0198c0a2-0000-7000-8000-0000000000c3
departure_tenant=$(uuid)
admin_user=$(uuid)
plain_user=$(uuid)
event_time=$now
stale_auth_time=$stale
future_auth_time=$future
xfcc_gateway=By=spiffe://cluster.local/ns/tender-app/sa/tender-reporting;URI=spiffe://cluster.local/ns/gateway/sa/envoy-gateway
xfcc_operator=By=spiffe://cluster.local/ns/tender-app/sa/tender-reporting;URI=spiffe://cluster.local/ns/tender-app/sa/operator
xfcc_tender_departure=By=spiffe://cluster.local/ns/tender-app/sa/tender-reporting;URI=spiffe://cluster.local/ns/tender-app/sa/tender-departure
xfcc_metrics_scraper=By=spiffe://cluster.local/ns/tender-app/sa/tender-reporting;URI=spiffe://cluster.local/ns/monitoring/sa/prometheus
EOF

status=0
if [ -d test/hurl/setup ]; then
  for f in test/hurl/setup/*.hurl; do
    if ! hurl --json --variables-file "$VARS" --report-junit "$JUNIT" "$f" > "$OUT/setup.json"; then
      echo "setup failed in $f" >&2
      jq -r '.entries[] | select(any(.asserts[]; .success == false)) | .calls[-1].request.url' "$OUT/setup.json" >&2 || true
      exit 1
    fi
    jq -r '.entries[].captures[]? | "\(.name)=\(.value)"' "$OUT/setup.json" >> "$VARS"
  done
fi

files=()
while IFS= read -r f; do files+=("$f"); done < <(find test/hurl -name '*.hurl' -not -path 'test/hurl/setup/*' | sort)
[ "${#files[@]}" -gt 0 ] || { echo "no Hurl file under test/hurl" >&2; exit 1; }

hurl --test --jobs "$JOBS" --variables-file "$VARS" --report-junit "$JUNIT" "${files[@]}" || status=$?

echo "JUnit report: $JUNIT"
exit "$status"
