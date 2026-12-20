#!/usr/bin/env bash
# Blackbox stack of the Tender Reporting Service: the compose dependencies (PostgreSQL, PgBouncer, Floci, the
# Pushgateway), WireMock for the peers (test/stubs) and the server binary on the host, configured by environment
# only. `make blackbox`, `make blackbox-down`, `make hurl` and `make schemathesis` call it; every port comes from a
# BLACKBOX_* variable the Makefile sets. The worker is not started: the API's routes read what the database holds.
#
# Usage: bash scripts/blackbox.sh up|down|status|env
set -euo pipefail

cd "$(dirname "$0")/.."

PROJECT="${BLACKBOX_PROJECT:-tender-reporting-blackbox}"
DIR="${BLACKBOX_DIR:-build/blackbox}"
HTTP_PORT="${BLACKBOX_HTTP_PORT:-38080}"
METRICS_PORT="${BLACKBOX_METRICS_PORT:-39090}"
POSTGRES_PORT="${BLACKBOX_POSTGRES_PORT:-35444}"
PGBOUNCER_PORT="${BLACKBOX_PGBOUNCER_PORT:-36444}"
FLOCI_PORT="${BLACKBOX_FLOCI_PORT:-34570}"
PUSHGATEWAY_PORT="${BLACKBOX_PUSHGATEWAY_PORT:-39094}"
WIREMOCK_PORT="${BLACKBOX_WIREMOCK_PORT:-38090}"
READY_TRIES="${BLACKBOX_READY_TRIES:-60}"

export BLACKBOX_POSTGRES_PORT="$POSTGRES_PORT" BLACKBOX_PGBOUNCER_PORT="$PGBOUNCER_PORT" BLACKBOX_FLOCI_PORT="$FLOCI_PORT" \
  BLACKBOX_PUSHGATEWAY_PORT="$PUSHGATEWAY_PORT" BLACKBOX_WIREMOCK_PORT="$WIREMOCK_PORT"

compose() { docker compose -p "$PROJECT" -f docker-compose.yml -f docker-compose.blackbox.yml "$@"; }

url() { printf 'http://localhost:%s' "$HTTP_PORT"; }

ready() { curl -fsS --max-time 2 "$(url)/readyz" >/dev/null 2>&1; }

write_env() {
  local secrets="$DIR/secrets" wm="http://localhost:$WIREMOCK_PORT" floci="http://localhost:$FLOCI_PORT"
  cat > "$DIR/env" <<EOF
APP_ENV=local
SERVICE_NAME=tender-reporting
OBSERVABILITY_DOMAIN=tender_management
LOG_LEVEL=info
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4317
OTEL_TRACES_SAMPLER_ARG=0
PROMETHEUS_PUSHGATEWAY_URL=http://localhost:$PUSHGATEWAY_PORT
DATABASE_URL_FILE=$secrets/database_url
WORKER_DATABASE_URL_FILE=$secrets/worker_database_url
MIGRATION_DATABASE_URL_FILE=$secrets/migration_database_url
PG_BOUNCER_MODE=true
TENDER_QUEUE_URL=$floci/000000000000/tender-reporting-q
ENGINE_QUEUE_URL=$floci/000000000000/wf-workflow-reporting-q
AWS_REGION=ap-south-1
AWS_ACCESS_KEY_ID=test
AWS_SECRET_ACCESS_KEY=test
AWS_ENDPOINT_URL=$floci
TENDER_BASE_URL=$wm/tender-service
ENGINE_BASE_URL=$wm/workflow-engine
TENDER_ACL_BASE_URL=$wm/tender-acl
CATALOG_BASE_URL=$wm/catalog
CALLER_GATEWAY=cluster.local/ns/gateway/sa/envoy-gateway
CALLER_OPERATOR=cluster.local/ns/tender-app/sa/operator
CALLER_TENDER_DEPARTURE=cluster.local/ns/tender-app/sa/tender-departure
CALLER_METRICS_SCRAPER=cluster.local/ns/monitoring/sa/prometheus
EOF
}

# seed fills the read model of one tenant for the report routes (scripts/blackbox-seed.sql), as the migration role.
seed() {
  psql -v ON_ERROR_STOP=1 -q -f scripts/blackbox-seed.sql "$(cat "$DIR/secrets/migration_database_url")" >"$DIR/seed.log" 2>&1 ||
    { echo "seeding failed; see $DIR/seed.log" >&2; exit 1; }
}

stop_server() {
  local pidfile="$DIR/server.pid" pid
  [ -f "$pidfile" ] || return 0
  pid=$(cat "$pidfile")
  if kill -0 "$pid" 2>/dev/null; then
    kill -TERM "$pid"
    for _ in $(seq 1 30); do kill -0 "$pid" 2>/dev/null || break; sleep 1; done
    kill -0 "$pid" 2>/dev/null && kill -KILL "$pid"
  fi
  rm -f "$pidfile"
}

up() {
  mkdir -p "$DIR"
  if ready; then seed; echo "blackbox stack already up at $(url)"; return 0; fi
  [ -x bin/server ] && [ -x bin/migrate ] || { echo "bin/server or bin/migrate is missing: run make build" >&2; exit 1; }
  local services=(postgres pgbouncer floci pushgateway wiremock)
  # Floci has exited during its first start on a fresh volume; one more start settles it.
  compose up -d --wait --wait-timeout 300 "${services[@]}" ||
    { echo "a dependency did not become healthy; starting once more" >&2; compose up -d --wait --wait-timeout 300 "${services[@]}"; }
  PGBOUNCER_ADDR="localhost:$PGBOUNCER_PORT" POSTGRES_ADDR="localhost:$POSTGRES_PORT" bash scripts/dev-secrets.sh "$DIR/secrets" >/dev/null
  write_env
  env -i PATH="$PATH" HOME="$HOME" bash -c "set -a; . '$DIR/env'; set +a; exec bin/migrate" >"$DIR/migrate.log" 2>&1 ||
    { echo "migration failed; see $DIR/migrate.log" >&2; exit 1; }
  seed
  env -i PATH="$PATH" HOME="$HOME" HTTP_PORT="$HTTP_PORT" METRICS_PORT="$METRICS_PORT" \
    bash -c "set -a; . '$DIR/env'; set +a; exec bin/server" >"$DIR/server.log" 2>&1 &
  echo $! > "$DIR/server.pid"
  for _ in $(seq 1 "$READY_TRIES"); do
    if ready; then echo "blackbox stack up at $(url) (logs in $DIR)"; return 0; fi
    kill -0 "$(cat "$DIR/server.pid")" 2>/dev/null || break
    sleep 1
  done
  echo "the server did not become ready; see $DIR/server.log" >&2
  tail -n 20 "$DIR/server.log" >&2 || true
  exit 1
}

down() {
  stop_server
  compose down -v --remove-orphans
}

case "${1:-}" in
  up) up ;;
  down) down ;;
  status) if ready; then echo "up at $(url)"; else echo "down"; exit 1; fi ;;
  env) mkdir -p "$DIR" && write_env ;;
  *) echo "usage: $0 up|down|status|env" >&2; exit 2 ;;
esac
