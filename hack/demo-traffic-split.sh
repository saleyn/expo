#!/usr/bin/env bash
# hack/demo-traffic-split.sh: Expo canary traffic-split demo for screen recording.
#
# Walks an Experiment's trafficPercent through 5 → 10 → 20 → 30, then drops it
# to 0, sending real HTTP traffic through nginx ingress and updating the Grafana
# dashboard live. With no argument it creates the demo canary first. With an
# experiment name it targets that existing Experiment and creates nothing.
#
# Run hack/demo-cluster.sh first to create the cluster, install nginx, Prometheus,
# Grafana, and the production baseline app. Then run this script.
#
# Without a cluster (bare demo): the script patches status.trafficServing directly
# so the Grafana metric animates even without a live traffic backend.
#
# Environment variables:
#   NAMESPACE          target namespace         (default: expo-demo)
#   STEP_DELAY         seconds per traffic step (default: 30)
#   CLEANUP            delete namespace on exit (default: false)
#   GRAFANA_URL        URL printed in hints     (default: http://localhost:3000)
#   TRAFFIC_GEN        send HTTP traffic loop   (default: false)
#   APP_HOST           ingress host:port        (default: localhost:8080)
#   APP_HOST_HEADER    HTTP Host header         (default: demo.example.com)
#   TRAFFIC_RPS        requests per second      (default: 5)
#
# Usage:
#   hack/demo-traffic-split.sh
#   hack/demo-traffic-split.sh <name>      (existing experiment-dyn-<name>)
#   TRAFFIC_GEN=true STEP_DELAY=30 hack/demo-traffic-split.sh
#   hack/demo-traffic-split.sh --help
#
# Options:
#   -h, --help         show this usage and exit

set -euo pipefail

NAMESPACE="${NAMESPACE:-expo-demo}"
NAME="experiment-dyn-demo-canary"
EXISTING=""
GRAFANA_URL="${GRAFANA_URL:-http://localhost:3000}"
STEP_DELAY="${STEP_DELAY:-30}"
CLEANUP="${CLEANUP:-false}"
TRAFFIC_GEN="${TRAFFIC_GEN:-false}"
APP_HOST="${APP_HOST:-localhost:8080}"
APP_HOST_HEADER="${APP_HOST_HEADER:-demo.example.com}"
TRAFFIC_RPS="${TRAFFIC_RPS:-5}"

TRAFFIC_GEN_PID=""

BOLD=$'\033[1m'; GREEN=$'\033[0;32m'; YELLOW=$'\033[0;33m'
CYAN=$'\033[0;36m'; DIM=$'\033[2m'; RED=$'\033[0;31m'; RESET=$'\033[0m'

step()  { echo; echo "${BOLD}${CYAN}▶  $*${RESET}"; }
ok()    { echo "   ${GREEN}✓  $*${RESET}"; }
info()  { echo "   $*"; }
warn()  { echo "   ${YELLOW}⚠  $*${RESET}"; }
die()   { echo; echo "${RED}ERROR: $*${RESET}" >&2; exit 1; }

# Prints the path of the expo CLI, quoted for the shell: the build of this
# checkout if there is one, else the one on PATH. Fails when there is neither.
find_expo() {
  local built path
  built="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/_build/expo"
  if [[ -x "$built" ]]; then
    path="$built"
  else
    path="$(type -P expo)" || return 1
  fi
  printf '%q\n' "$path"
}

# ---------------------------------------------------------------------------

check_prereqs() {
  step "Checking prerequisites"
  local missing=0
  command -v kubectl &>/dev/null || { warn "kubectl not found"; missing=1; }
  if ! kubectl get deployment expo-controller-manager -n expo-system \
       --request-timeout=5s &>/dev/null 2>&1; then
    warn "expo-controller-manager not found in expo-system."
    warn "Run hack/demo-cluster.sh first, or deploy the controller manually."
    missing=1
  fi
  [[ $missing -eq 0 ]] || die "Prerequisites not met; see warnings above."
  ok "kubectl and Expo controller present"
}

create_namespace() {
  step "Ensuring namespace ${NAMESPACE}"
  if kubectl get namespace "$NAMESPACE" &>/dev/null 2>&1; then
    warn "Namespace $NAMESPACE already exists; reusing it."
  else
    kubectl create namespace "$NAMESPACE"
    ok "created"
  fi
}

apply_experiment() {
  step "Applying demo canary experiment"
  kubectl apply -f - <<EOF
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: ${NAME}
  namespace: ${NAMESPACE}
spec:
  branch: feature/demo-canary
  workloadType: Deployment
  replicas: 2
  image: nginx:stable-alpine
  traffic: split
  trafficPercent: 5
  host: ${APP_HOST_HEADER}
  ttl: "1h"
  config:
    LOG_LEVEL: info
  enabled: true
EOF
  ok "applied ${NAME} in ${NAMESPACE}"
}

wait_for_running() {
  step "Waiting for experiment to reach Running phase (up to 2 min)"
  local deadline=$((SECONDS + 120))
  local phase=""
  while [[ $SECONDS -lt $deadline ]]; do
    phase=$(kubectl get experiment "$NAME" -n "$NAMESPACE" \
              -o jsonpath='{.status.phase}' 2>/dev/null || echo "")
    if [[ "$phase" == "Running" ]]; then
      ok "phase: Running"
      # Also wait for podsReady when a live backend is present.
      local pods=""
      for _ in $(seq 1 12); do
        pods=$(kubectl get experiment "$NAME" -n "$NAMESPACE" \
                 -o jsonpath='{.status.podsReady}' 2>/dev/null || echo "")
        [[ "${pods}" == "2/2" ]] && break
        sleep 5
      done
      info "pods: ${pods:-<not set>}"
      return 0
    fi
    printf "   phase=%-10s\r" "${phase:-<not set>}"
    sleep 5
  done
  echo
  warn "Experiment did not reach Running within 2 minutes (phase=${phase:-<not set>})."
  warn "No live traffic backend detected. Continuing by patching status directly —"
  warn "the expo_experiment_traffic_percent metric will still animate in Grafana."
}

# ---------------------------------------------------------------------------
# Traffic generation
# ---------------------------------------------------------------------------

start_traffic_gen() {
  [[ "${TRAFFIC_GEN}" == "true" ]] || return 0
  step "Starting background HTTP traffic (${TRAFFIC_RPS} req/s → ${APP_HOST})"

  # Verify the endpoint is reachable.
  if ! curl -sf -H "Host: ${APP_HOST_HEADER}" \
       "http://${APP_HOST}/" --max-time 3 &>/dev/null 2>&1; then
    warn "Cannot reach http://${APP_HOST}/ with Host: ${APP_HOST_HEADER}"
    warn "Skipping traffic generation. Verify the ingress port-forward or LoadBalancer."
    TRAFFIC_GEN="false"
    return 0
  fi

  local interval
  # Compute sleep interval as 1/RPS. Use awk for portability.
  interval=$(awk "BEGIN {printf \"%.3f\", 1/${TRAFFIC_RPS}}")

  (
    total=0; prod=0; canary=0
    while true; do
      resp=$(curl -sf -H "Host: ${APP_HOST_HEADER}" \
               --max-time 2 "http://${APP_HOST}/" 2>/dev/null || echo "ERROR")
      total=$((total + 1))
      if echo "$resp" | grep -q "PRODUCTION"; then
        prod=$((prod + 1))
      elif echo "$resp" | grep -qi "nginx\|welcome\|EXPERIMENT"; then
        canary=$((canary + 1))
      fi
      # Print a summary every 20 requests.
      if (( total % 20 == 0 )); then
        local pct_prod pct_canary
        pct_prod=$(awk "BEGIN {printf \"%d\", ${prod} * 100 / ${total}}")
        pct_canary=$(awk "BEGIN {printf \"%d\", ${canary} * 100 / ${total}}")
        printf "   ${DIM}[traffic] total=%-5d  production=%3d%%  canary=%3d%%${RESET}\n" \
          "$total" "$pct_prod" "$pct_canary"
      fi
      sleep "${interval}"
    done
  ) &
  TRAFFIC_GEN_PID=$!
  ok "traffic generator PID=${TRAFFIC_GEN_PID}"
}

stop_traffic_gen() {
  [[ -n "${TRAFFIC_GEN_PID}" ]] || return 0
  kill "${TRAFFIC_GEN_PID}" 2>/dev/null || true
  TRAFFIC_GEN_PID=""
}

# ---------------------------------------------------------------------------
# Traffic stepping
# ---------------------------------------------------------------------------

set_traffic() {
  local pct=$1
  step "Setting trafficPercent → ${pct}%"

  # Patch the spec so the controller and audit log see the intent.
  kubectl patch experiment "$NAME" -n "$NAMESPACE" \
    --type=merge -p "{\"spec\":{\"trafficPercent\":${pct}}}"
  ok "spec.trafficPercent = ${pct}"

  # Wait up to 15 s for the controller to update status.trafficServing. With a
  # live nginx backend the reconcile cycle writes this automatically; without
  # one we fall back to a direct status patch so the metric still animates.
  local deadline=$((SECONDS + 15))
  local actual=""
  while [[ $SECONDS -lt $deadline ]]; do
    actual=$(kubectl get experiment "$NAME" -n "$NAMESPACE" \
               -o jsonpath='{.status.trafficServing}' 2>/dev/null || echo "")
    [[ "${actual}" == "${pct}%" ]] && break
    sleep 2
  done

  if [[ "${actual}" == "${pct}%" ]]; then
    ok "status.trafficServing = ${pct}%  (set by controller)"
  else
    # No live backend: patch status directly for the demo metric.
    kubectl patch experiment "$NAME" -n "$NAMESPACE" \
      --subresource=status --type=merge \
      -p "{\"status\":{\"trafficServing\":\"${pct}%\",\"phase\":\"Running\",\"podsReady\":\"2/2\"}}"
    ok "status.trafficServing = ${pct}%  (patched — no live backend)"
  fi
  info "expo_experiment_traffic_percent will update on the next Prometheus scrape"
}

# ---------------------------------------------------------------------------

print_dashboard_hint() {
  echo
  echo "  ${BOLD}Open the Grafana dashboard before you start recording:${RESET}"
  echo
  echo "  ${CYAN}${GRAFANA_URL}/d/expo-controller-v1/expo-controller${RESET}"
  echo
  echo "  Filter the Namespace dropdown to ${BOLD}${NAMESPACE}${RESET}."
  echo "  The 'Traffic Split %' panel will animate as each step runs."
  if [[ "${TRAFFIC_GEN}" == "true" ]]; then
    echo
    echo "  HTTP traffic will flow to ${APP_HOST} at ${TRAFFIC_RPS} req/s."
    echo "  'PRODUCTION' responses = production pods; nginx default = canary pods."
  fi
  echo
  read -r -p "   Press Enter when Grafana is open and recording has started... "
}

run_demo() {
  print_dashboard_hint
  start_traffic_gen

  local steps=(5 10 20 30)
  for pct in "${steps[@]}"; do
    set_traffic "$pct"
    info "Holding at ${pct}% for ${STEP_DELAY}s."
    sleep "$STEP_DELAY"
  done

  set_traffic 0

  stop_traffic_gen

  step "Demo complete"
  ok "Experiment ${NAME} was rolled back to 0% of traffic."
  echo
  info "Next steps:"
  info "  More than 30%: first raise the budget with 'kubectl annotate ingress production-app -n ${NAMESPACE} --overwrite expo.aleynikov.org/max-traffic-percent=100'"
  info "  Full rollout:  kubectl patch experiment ${NAME} -n ${NAMESPACE} --type=merge -p '{\"spec\":{\"trafficPercent\":100}}'"
  info "  Rollback:      kubectl patch experiment ${NAME} -n ${NAMESPACE} --type=merge -p '{\"spec\":{\"trafficPercent\":0}}'"
  info "  Disable:       kubectl patch experiment ${NAME} -n ${NAMESPACE} --type=merge -p '{\"spec\":{\"enabled\":false}}'"
  echo
  info "Alternatively, use the Expo CLI:"
  local expo
  if ! expo="$(find_expo)"; then
    expo="expo"
    info "  (NOTE: 'expo' not found; build it with 'make build-cli' or add it to PATH)"
  fi
  info "  Full rollout:  ${expo} set-traffic ${NAME} -n ${NAMESPACE} --percent 100"
  info "  Rollback:      ${expo} set-traffic ${NAME} -n ${NAMESPACE} --percent 0"
  info "  Disable:       ${expo} disable ${NAME} -n ${NAMESPACE}"
  echo
  info "To clean up the demo namespace and delete the cluster resources, run:"
  info "  hack/demo-cluster.sh --teardown"
  echo
}

# ---------------------------------------------------------------------------

cleanup() {
  local status=$?
  trap - EXIT
  stop_traffic_gen
  if [[ -n "${EXISTING}" ]]; then
    info "Experiment ${NAME} and namespace ${NAMESPACE} left in place (existing experiment)."
  elif [[ "${CLEANUP}" == "true" ]]; then
    echo
    step "Cleaning up namespace ${NAMESPACE}"
    kubectl delete namespace "$NAMESPACE" --ignore-not-found
    ok "namespace ${NAMESPACE} deleted"
  else
    info "Namespace ${NAMESPACE} left in place (CLEANUP=false)."
    info "Remove:  kubectl delete namespace ${NAMESPACE}"
  fi
  exit "$status"
}

usage() {
  cat <<'USAGE'
Usage: hack/demo-traffic-split.sh [<name>] [-h|--help]

Walks the trafficPercent of a split Experiment through 5, 10, 20 and 30, then
sets it to 0. Run hack/demo-cluster.sh first.

Without <name>, creates the demo canary experiment-dyn-demo-canary. With <name>,
targets the existing Experiment experiment-dyn-<name>, which must exist; the
name gets the experiment-dyn- prefix when it is missing. Targeting an existing
Experiment never deletes the namespace, even with CLEANUP=true.

The namespace is kept at exit unless CLEANUP=true and the demo created it.

Options:
  -h, --help   show this usage and exit

Environment variables:
  NAMESPACE        target namespace         (default: expo-demo)
  STEP_DELAY       seconds per traffic step (default: 30)
  CLEANUP          delete namespace on exit (default: false)
  GRAFANA_URL      URL printed in hints     (default: http://localhost:3000)
  TRAFFIC_GEN      send HTTP traffic loop   (default: false)
  APP_HOST         ingress host:port        (default: localhost:8080)
  APP_HOST_HEADER  HTTP Host header         (default: demo.example.com)
  TRAFFIC_RPS      requests per second      (default: 5)
USAGE
}

main() {
  local target=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      -h|--help)
        usage
        exit 0
        ;;
      -*)
        usage >&2
        die "Unknown option: $1"
        ;;
      *)
        [[ -z "${target}" ]] || die "Give at most one Experiment name, got '${target}' and '$1'"
        target="$1"
        ;;
    esac
    shift
  done

  if [[ -n "${target}" ]]; then
    case "${target}" in
      experiment-dyn-*) NAME="${target}" ;;
      *) NAME="experiment-dyn-${target}" ;;
    esac
    [[ "${NAME}" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ && ${#NAME} -le 63 ]] \
      || die "Experiment name must be a lowercase DNS label up to 63 characters, got '${NAME}'"
    EXISTING=true
  fi

  echo
  echo "${BOLD}Expo Traffic-Split Demo${RESET}"
  echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
  echo "  Namespace:    ${NAMESPACE}"
  echo "  Experiment:   ${NAME}$([[ -n "${EXISTING}" ]] && echo " (existing)")"
  echo "  Steps:        5 → 10 → 20 → 30% (${STEP_DELAY}s each), then 0%"
  echo "  Traffic gen:  ${TRAFFIC_GEN}  (${APP_HOST_HEADER} via ${APP_HOST})"
  echo "  Grafana:      ${GRAFANA_URL}"
  echo "  Cleanup:      ${CLEANUP}"
  echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"

  check_prereqs
  trap cleanup EXIT

  if [[ -n "${EXISTING}" ]]; then
    step "Checking experiment ${NAME}"
    kubectl get experiment "${NAME}" -n "${NAMESPACE}" &>/dev/null \
      || die "Experiment ${NAME} not found in ${NAMESPACE}; create it with hack/demo-cluster.sh --add-experiment ${target}"
    ok "found ${NAME} in ${NAMESPACE}"
  else
    create_namespace
    apply_experiment
  fi
  wait_for_running
  run_demo
}

main "$@"
