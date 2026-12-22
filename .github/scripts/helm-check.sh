#!/usr/bin/env bash
# Helm check: helm lint, then helm template and kubeconform validation of the rendered chart for every environment's
# values (base, base+dev, base+staging, base+prod), then the checks the chart must keep (container names the restart
# alert matches, the two Deployments, the CronJob, the migration hook, the callers the policy admits).
#
# Run by `make helm-check`, part of `make ci-local`. CI does not run it.
#
# kubeconform runs with -ignore-missing-schemas:
#   VALIDATED  Deployment, Service, ServiceAccount, CronJob, Job, NetworkPolicy, HorizontalPodAutoscaler,
#              PodDisruptionBudget
#   SKIPPED    ServiceMonitor, PrometheusRule (prometheus-operator); AuthorizationPolicy, VirtualService,
#              DestinationRule (Istio)
set -euo pipefail

CHART_DIR="deploy/helm/tender-reporting"
BASE_VALUES="${CHART_DIR}/values.yaml"
HELM_VERSION="v3.16.3"
KUBECONFORM_VERSION="v0.6.7"
K8S_VERSION="1.31.0"
RELEASE_NAME="tender-reporting"
NAMESPACE="tender-app"

# The chart requires a digest-pinned image; the check renders with a fixed one.
SHARED_SETS=(
  "--set" "image.digest=sha256:0000000000000000000000000000000000000000000000000000000000000000"
)

FAILED=0

if ! command -v helm >/dev/null 2>&1; then
  echo "helm not found: installing ${HELM_VERSION} via go install"
  go install "helm.sh/helm/v3/cmd/helm@${HELM_VERSION}"
fi
if ! command -v kubeconform >/dev/null 2>&1; then
  echo "kubeconform not found: installing ${KUBECONFORM_VERSION} via go install"
  go install "github.com/yannh/kubeconform/cmd/kubeconform@${KUBECONFORM_VERSION}"
fi

for env in dev staging prod; do
  echo "helm lint [${env}]"
  if ! helm lint "${CHART_DIR}" "${SHARED_SETS[@]}" -f "${BASE_VALUES}" -f "${CHART_DIR}/values-${env}.yaml"; then
    echo "::error file=${CHART_DIR},title=helm lint [${env}]::helm lint failed for [${env}]"
    FAILED=1
  fi
done

run_combo() {
  local label="$1"; shift
  echo "helm template + kubeconform [${label}]"
  local rendered
  if ! rendered=$(helm template "${RELEASE_NAME}" "${CHART_DIR}" "${SHARED_SETS[@]}" --namespace "${NAMESPACE}" \
      -f "${BASE_VALUES}" "$@" 2>&1); then
    echo "::error file=${CHART_DIR},title=helm template [${label}]::helm template failed for [${label}]"
    printf '%s\n' "${rendered}"
    FAILED=1
    return
  fi
  if ! printf '%s\n' "${rendered}" \
      | kubeconform -strict -summary -ignore-missing-schemas -kubernetes-version "${K8S_VERSION}" -output pretty; then
    echo "::error file=${CHART_DIR},title=kubeconform [${label}]::manifest validation failed for [${label}]"
    FAILED=1
  fi
}

run_combo "base"         --set env.APP_ENV=dev
run_combo "base+dev"     -f "${CHART_DIR}/values-dev.yaml"
run_combo "base+staging" -f "${CHART_DIR}/values-staging.yaml"
run_combo "base+prod"    -f "${CHART_DIR}/values-prod.yaml"

# The shape LLD §7.1, §6.2 and §7.4 require of the rendered chart.
rendered=$(helm template "${RELEASE_NAME}" "${CHART_DIR}" "${SHARED_SETS[@]}" --namespace "${NAMESPACE}" \
  -f "${BASE_VALUES}" -f "${CHART_DIR}/values-prod.yaml")
require() {
  if ! grep -q -- "$1" <<<"${rendered}"; then
    echo "::error file=${CHART_DIR},title=chart shape::the rendered chart lacks: $2"
    FAILED=1
  fi
}
require "name: tender-reporting-worker$" "the worker Deployment"
require "name: tender-reporting-inbox-prune$" "the inbox prune CronJob"
require "name: tender-reporting-migrate$" "the migration Job"
require "helm.sh/hook\": pre-install,pre-upgrade" "the migration Job as a pre-install and pre-upgrade hook"
require "concurrencyPolicy: Forbid" "concurrencyPolicy Forbid on the CronJob"
require "- name: tender-reporting-worker$" "the worker container name the restart alert matches"
require "- name: tender-reporting$" "the API container name the restart alert matches"
require "kind: PrometheusRule" "the PrometheusRule"
require "/api/v1/internal/tenants/{\*}/rebuild" "the operator's rebuild route in the AuthorizationPolicy"
require "/api/v1/internal/tenants/{\*}/read-model" "the departure job's deletion route in the AuthorizationPolicy"
require "ns/tender-app/sa/tender-departure" "the Tender departure principal"

# Helm creates a release's own resources only after its pre-install hooks, so what the migration Job needs is a hook of
# a lower weight than the Job itself.
weight_of() { # $1 kind, $2 name: the hook weight of that rendered resource, empty when it is no pre-install hook
  awk -v RS='\n---' -v kind="kind: $1\n" -v name="\n  name: $2\n" '
    index($0 "\n", kind) && index($0 "\n", name) && /helm.sh\/hook": pre-install,pre-upgrade/ {
      if (match($0, /helm.sh\/hook-weight": "-?[0-9]+/)) { w = substr($0, RSTART, RLENGTH); sub(/.*"/, "", w); print w }
    }' <<<"${rendered}"
}
job_weight=$(weight_of Job tender-reporting-migrate)
for needed in "ServiceAccount tender-reporting-migrator" "NetworkPolicy tender-reporting-migrate"; do
  read -r kind name <<<"${needed}"
  weight=$(weight_of "${kind}" "${name}")
  if [ -z "${weight}" ] || [ -z "${job_weight}" ] || [ "${weight}" -ge "${job_weight}" ]; then
    echo "::error file=${CHART_DIR},title=chart shape::${needed} is not a hook ahead of the migration Job"
    FAILED=1
  fi
done

# Every runbook_url of the alert rules is a section of docs/runbooks.md (LLD §7.4 item 4).
for anchor in $(grep -o 'runbooks.md#[a-z-]*' "${CHART_DIR}/files/tender_reporting_alerts.yaml" | cut -d'#' -f2 | sort -u); do
  if ! grep -qi "^## ${anchor//-/ }\$" docs/runbooks.md; then
    echo "::error file=docs/runbooks.md,title=runbook::no section answers the runbook_url anchor #${anchor}"
    FAILED=1
  fi
done

if [ "${FAILED}" -ne 0 ]; then
  echo "::error::Helm check failed"
  exit 1
fi
echo "helm check passed: lint dev, staging, prod | base | base+dev | base+staging | base+prod"
echo "CRD schema coverage: ServiceMonitor, PrometheusRule, AuthorizationPolicy, VirtualService, DestinationRule skipped"
