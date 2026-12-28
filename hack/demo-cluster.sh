#!/usr/bin/env bash
# hack/demo-cluster.sh: Bootstrap a k3d cluster for the Expo traffic-split demo.
#
# Sets up in one command:
#   • k3d cluster with nginx ingress on host port 8080
#   • kube-prometheus-stack (Prometheus + Grafana on port 3000 via port-forward)
#   • Expo controller with ServiceMonitor and RBAC for Prometheus
#   • Production baseline app in expo-demo (nginx serving "PRODUCTION")
#   • Expo Grafana dashboard pre-imported
#
# After setup run:
#   export KUBECONFIG=<path printed>
#   hack/demo-traffic-split.sh   (use TRAFFIC_GEN=true for HTTP traffic)
#
# Usage:
#   hack/demo-cluster.sh
#   hack/demo-cluster.sh --scrape-interval 10s
#   hack/demo-cluster.sh --teardown
#   hack/demo-cluster.sh --add-experiment <name>
#   hack/demo-cluster.sh --delete-experiment <name>
#
# Variables:
#   CLUSTER_NAME     k3d cluster name         (default: expo-demo)
#   IMG              controller image tag     (default: localhost/expo:demo)
#   SCRAPE_INTERVAL  Prometheus scrape period (default: 5s)
#
# Options:
#   --scrape-interval <duration>  how often Prometheus scrapes the metrics,
#                                 e.g. 5s, 10s or 1m; overrides SCRAPE_INTERVAL
#   --teardown                    remove the cluster
#   --add-experiment <name>       add a 5% canary Experiment named
#                                 experiment-dyn-<name>, with 1 pod by default
#   --replicas <n>                pods of the added Experiment (default: 1);
#                                 needs --add-experiment
#   --delete-experiment <name>    delete experiment-dyn-<name>; the controller
#                                 cleans up
#   -h, --help                    show this usage and exit
#
# Prerequisites: k3d, helm, kubectl, podman or docker, make

set -euo pipefail

# --- chart versions ---------------------------------------------------------
# Update these when you want newer Prometheus/Grafana or nginx.
KUBE_PROM_VERSION="65.3.1"
INGRESS_NGINX_VERSION="4.10.1"

# --- config -----------------------------------------------------------------
CLUSTER_NAME="${CLUSTER_NAME:-expo-demo}"
IMG="${IMG:-localhost/expo:demo}"
NAMESPACE="${NAMESPACE:-expo-demo}"
APP_HOST_HEADER="${APP_HOST_HEADER:-demo.example.com}"
SCRAPE_INTERVAL="${SCRAPE_INTERVAL:-5s}"
KUBECONFIG_DIR="${KUBECONFIG_DIR:-/tmp}"
KUBECONFIG="${KUBECONFIG_DIR}/kubeconfig-${CLUSTER_NAME}"
REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WORKDIR="$(mktemp -d)"

# podman rootful socket path; irrelevant when using docker
PODMAN_SOCKET="/run/podman/podman.sock"
PODMAN_SOCKET_URL="unix://${PODMAN_SOCKET}"
PODMAN_SVC_PID=""

CONTAINER_TOOL=""

export KUBECONFIG

# --- output helpers ---------------------------------------------------------
BOLD=$'\033[1m'; GREEN=$'\033[0;32m'; YELLOW=$'\033[0;33m'
CYAN=$'\033[0;36m'; RED=$'\033[0;31m'; DIM=$'\033[2m'; RESET=$'\033[0m'

step()  { echo; echo "${BOLD}${CYAN}▶  $*${RESET}"; }
ok()    { echo "   ${GREEN}✓  $*${RESET}"; }
info()  { echo "   $*"; }
warn()  { echo "   ${YELLOW}⚠  $*${RESET}"; }
die()   { echo; echo "${RED}ERROR: $*${RESET}" >&2; exit 1; }

# ---------------------------------------------------------------------------
# Prerequisites
# ---------------------------------------------------------------------------

check_deps() {
  step "Checking prerequisites"
  local missing=0
  for cmd in k3d helm kubectl make; do
    if command -v "$cmd" &>/dev/null; then
      ok "$cmd"
    else
      warn "not found: $cmd"; missing=1
    fi
  done
  if command -v podman &>/dev/null; then
    CONTAINER_TOOL=podman; ok "container tool: podman"
  elif command -v docker &>/dev/null; then
    CONTAINER_TOOL=docker; ok "container tool: docker"
  else
    warn "podman or docker required"; missing=1
  fi
  [[ $missing -eq 0 ]] || die "Prerequisites not met; install the missing tools and retry."
}

# ---------------------------------------------------------------------------
# Container daemon / k3d helpers
# ---------------------------------------------------------------------------

# k3d needs to reach the container daemon. Rootful podman requires a running
# API socket. Docker is available on its own socket without extra setup.
start_podman_service() {
  [[ "${CONTAINER_TOOL}" == "podman" ]] || return 0
  if sudo test -S "${PODMAN_SOCKET}" 2>/dev/null; then
    ok "rootful podman socket is already running"
    return 0
  fi
  step "Starting rootful podman API service"
  sudo podman system service --time=0 "${PODMAN_SOCKET_URL}" \
    > "${WORKDIR}/podman-svc.log" 2>&1 &
  PODMAN_SVC_PID=$!
  for _ in $(seq 1 30); do
    sudo test -S "${PODMAN_SOCKET}" && break || sleep 1
  done
  sudo test -S "${PODMAN_SOCKET}" \
    || die "podman socket did not appear; see ${WORKDIR}/podman-svc.log"
  ok "rootful podman socket ready"
}

k3d_run() {
  if [[ "${CONTAINER_TOOL}" == "podman" ]]; then
    sudo env DOCKER_HOST="${PODMAN_SOCKET_URL}" k3d "$@"
  else
    k3d "$@"
  fi
}

# ---------------------------------------------------------------------------
# Cluster
# ---------------------------------------------------------------------------

create_cluster() {
  step "Creating k3d cluster '${CLUSTER_NAME}'"
  if k3d_run cluster list 2>/dev/null | awk '{print $1}' | grep -qx "${CLUSTER_NAME}"; then
    warn "Cluster '${CLUSTER_NAME}' already exists; reusing it."
    k3d_run kubeconfig get "${CLUSTER_NAME}" > "${KUBECONFIG}"
    ok "KUBECONFIG=${KUBECONFIG}"
    return 0
  fi
  # Port 8080 → nginx LB :80 on the cluster so curl http://localhost:8080/ works.
  k3d_run cluster create "${CLUSTER_NAME}" \
    --agents 2 --servers 1 \
    --port "8080:80@loadbalancer" \
    --k3s-arg "--disable=metrics-server@server:*" \
    --k3s-arg "--disable=traefik@server:*" \
    --kubeconfig-update-default=false \
    --kubeconfig-switch-context=false \
    --wait
  k3d_run kubeconfig get "${CLUSTER_NAME}" > "${KUBECONFIG}"
  kubectl wait --for=condition=Ready node --all --timeout=180s
  ok "KUBECONFIG=${KUBECONFIG}"
}

# ---------------------------------------------------------------------------
# Helm charts
# ---------------------------------------------------------------------------

add_helm_repos() {
  step "Updating helm repos"
  helm repo add ingress-nginx   https://kubernetes.github.io/ingress-nginx          2>/dev/null || true
  helm repo add prometheus-community https://prometheus-community.github.io/helm-charts 2>/dev/null || true
  helm repo update
  ok "repos up to date"
}

install_ingress_nginx() {
  step "Installing ingress-nginx ${INGRESS_NGINX_VERSION}"
  if helm status ingress-nginx -n ingress-nginx &>/dev/null 2>&1; then
    ok "already installed; skipping"
    return 0
  fi
  helm install ingress-nginx ingress-nginx/ingress-nginx \
    --version "${INGRESS_NGINX_VERSION}" \
    --namespace ingress-nginx --create-namespace \
    --set controller.service.type=LoadBalancer \
    --wait --timeout 5m
  ok "ingress-nginx ready"
}

install_monitoring() {
  step "Installing kube-prometheus-stack ${KUBE_PROM_VERSION}"
  if helm status monitoring -n monitoring &>/dev/null 2>&1; then
    ok "already installed; skipping"
    warn "The scrape interval of an existing install is not changed; use helm upgrade to change it"
    return 0
  fi
  helm install monitoring prometheus-community/kube-prometheus-stack \
    --version "${KUBE_PROM_VERSION}" \
    --namespace monitoring --create-namespace \
    --set grafana.adminPassword=admin \
    --set prometheus.prometheusSpec.serviceMonitorSelectorNilUsesHelmValues=false \
    --set prometheus.prometheusSpec.podMonitorSelectorNilUsesHelmValues=false \
    --set prometheus.prometheusSpec.scrapeInterval="${SCRAPE_INTERVAL}" \
    --wait --timeout 15m
  ok "Prometheus + Grafana ready"
}

# ---------------------------------------------------------------------------
# Expo controller
# ---------------------------------------------------------------------------

build_and_load_expo() {
  step "Building Expo controller image ${IMG}"
  cd "${REPO_ROOT}"
  make docker-build IMG="${IMG}" CONTAINER_TOOL="${CONTAINER_TOOL}"

  local tar="${WORKDIR}/expo-controller.tar"
  if [[ "${CONTAINER_TOOL}" == "podman" ]]; then
    podman save -o "${tar}" "${IMG}"
  else
    docker save -o "${tar}" "${IMG}"
  fi
  k3d_run image import "${tar}" -c "${CLUSTER_NAME}"
  ok "image imported into cluster"
}

install_expo() {
  step "Installing Expo controller"
  cd "${REPO_ROOT}"
  make install                   # installs CRDs
  make deploy IMG="${IMG}"       # deploys controller Deployment, RBAC, Services
  # `make deploy` runs `kustomize edit set image`, which rewrites the tracked
  # config/manager/kustomization.yaml in place. Restore it so the demo does not
  # leave the working tree dirty. Guarded: a no-op outside a git checkout.
  git -C "${REPO_ROOT}" checkout -- config/manager/kustomization.yaml 2>/dev/null || true
  kubectl rollout status deployment/expo-controller-manager \
    -n expo-system --timeout=120s
  ok "expo-controller-manager running"
}

enable_expo_metrics() {
  step "Applying ServiceMonitor and Prometheus RBAC"
  cd "${REPO_ROOT}"

  # The prometheus kustomization sets namespace: system; override it here.
  kubectl kustomize config/prometheus/ \
    | sed 's/namespace: system/namespace: expo-system/g' \
    | kubectl apply -f -

  # Prometheus (kube-prometheus-stack release "monitoring") needs the
  # metrics-reader ClusterRole to authenticate against the controller's /metrics.
  kubectl create clusterrolebinding prometheus-expo-metrics \
    --clusterrole=metrics-reader \
    --serviceaccount=monitoring:monitoring-kube-prometheus-prometheus \
    --dry-run=client -o yaml | kubectl apply -f -

  ok "Prometheus can scrape expo-system/metrics"
}

# ---------------------------------------------------------------------------
# Production baseline app
# ---------------------------------------------------------------------------

deploy_production_app() {
  step "Deploying production baseline app"
  kubectl create namespace expo-demo --dry-run=client -o yaml | kubectl apply -f -

  kubectl apply -f - <<'EOF'
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: production-html
  namespace: expo-demo
data:
  index.html: "PRODUCTION\n"
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: production-app
  namespace: expo-demo
  labels:
    app: production-app
spec:
  replicas: 3
  selector:
    matchLabels:
      app: production-app
  template:
    metadata:
      labels:
        app: production-app
    spec:
      containers:
      - name: app
        image: nginx:stable-alpine
        ports:
        - containerPort: 80
        volumeMounts:
        - name: html
          mountPath: /usr/share/nginx/html
      volumes:
      - name: html
        configMap:
          name: production-html
---
apiVersion: v1
kind: Service
metadata:
  name: production-app
  namespace: expo-demo
spec:
  selector:
    app: production-app
  ports:
  - port: 80
    targetPort: 80
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: production-app
  namespace: expo-demo
  annotations:
    nginx.ingress.kubernetes.io/rewrite-target: /
    # demo-traffic-split.sh goes to 30%, above the default budget of 20%.
    expo.aleynikov.org/max-traffic-percent: "30"
spec:
  ingressClassName: nginx
  rules:
  - host: demo.example.com
    http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: production-app
            port:
              number: 80
EOF

  kubectl rollout status deployment/production-app -n expo-demo --timeout=60s
  ok "production-app ready (3 replicas)"
  info "Verify: curl -s -H 'Host: demo.example.com' http://localhost:8080/"
}

# ---------------------------------------------------------------------------
# Grafana dashboard import
# ---------------------------------------------------------------------------

import_grafana_dashboard() {
  step "Importing Grafana dashboard"

  # Open a temporary port-forward to Grafana on 3001 (avoid conflicting with
  # the persistent port-forward the user will set up on 3000).
  kubectl port-forward -n monitoring svc/monitoring-grafana 3001:80 \
    > "${WORKDIR}/grafana-pf.log" 2>&1 &
  local pf_pid=$!
  # Ensure the port-forward is killed when this function returns.
  local pf_cleanup="kill ${pf_pid} 2>/dev/null || true"
  trap "${pf_cleanup}; $(trap -p EXIT | grep -oP "(?<=trap -- ').*(?=' EXIT)" 2>/dev/null || true)" EXIT

  # Wait for Grafana to respond.
  local up=false
  for _ in $(seq 1 20); do
    curl -sf http://localhost:3001/api/health &>/dev/null && up=true && break
    sleep 2
  done
  if [[ "${up}" != "true" ]]; then
    warn "Grafana did not respond on :3001; skipping dashboard import."
    warn "Import manually: Grafana → Dashboards → Import → config/grafana/dashboard.json"
    eval "${pf_cleanup}"
    return 0
  fi

  # Resolve the actual Prometheus datasource UID in Grafana.
  local prom_uid
  prom_uid=$(curl -sf -u "admin:admin" \
    "http://localhost:3001/api/datasources/name/Prometheus" 2>/dev/null \
    | python3 -c "import sys,json; print(json.load(sys.stdin).get('uid','prometheus'))" \
    2>/dev/null || echo "prometheus")

  # Substitute ${DS_PROMETHEUS} → actual UID and strip the __inputs/__requires
  # keys so the import API accepts the payload directly.
  local dashboard_payload
  dashboard_payload=$(python3 - "${REPO_ROOT}/config/grafana/dashboard.json" <<PYEOF
import json, sys
with open(sys.argv[1]) as f:
    d = json.load(f)
ds_name = "DS_PROMETHEUS"
if d.get("__inputs"):
    ds_name = d["__inputs"][0].get("name", ds_name)
d.pop("__inputs", None)
d.pop("__requires", None)
d.pop("id", None)
raw = json.dumps(d).replace("\${" + ds_name + "}", "${prom_uid}")
print(raw)
PYEOF
)

  local result
  result=$(curl -sf -X POST "http://localhost:3001/api/dashboards/import" \
    -u "admin:admin" \
    -H "Content-Type: application/json" \
    -d "{\"dashboard\":${dashboard_payload},\"folderId\":0,\"overwrite\":true}" \
    2>/dev/null || echo '{}')

  local url
  url=$(echo "${result}" | python3 -c "import sys,json; print(json.load(sys.stdin).get('url','?'))" 2>/dev/null || echo "?")
  ok "dashboard imported → ${url}"

  eval "${pf_cleanup}"
  # Restore the original EXIT trap (drop the pf_cleanup we prepended).
  trap cleanup_workdir EXIT
}

# ---------------------------------------------------------------------------
# Teardown
# ---------------------------------------------------------------------------

teardown() {
  step "Tearing down cluster '${CLUSTER_NAME}'"
  k3d_run cluster delete "${CLUSTER_NAME}" 2>/dev/null || warn "cluster not found"
  if [[ -n "${PODMAN_SVC_PID}" ]]; then
    sudo pkill -f "[p]odman system service --time=0 ${PODMAN_SOCKET_URL}" 2>/dev/null || true
  fi
  rm -f "${KUBECONFIG}"
  ok "done"
}

cleanup_workdir() { rm -rf "${WORKDIR}"; }

# ---------------------------------------------------------------------------
# Final instructions
# ---------------------------------------------------------------------------

print_instructions() {
  echo
  echo "${BOLD}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${RESET}"
  echo "${BOLD}>>>  Expo demo cluster is ready  <<<                 ${RESET}"
  echo "${BOLD}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${RESET}"
  echo
  echo "  ${BOLD}1. Export KUBECONFIG${RESET}"
  echo "       export KUBECONFIG=${KUBECONFIG}"
  echo
  echo "  ${BOLD}2. Open Grafana in your browser${RESET} (start before recording)"
  echo "     ${DIM}Port-forward:${RESET}"
  echo "       kubectl port-forward -n monitoring svc/monitoring-grafana 3000:80 &"
  echo "     ${CYAN}http://localhost:3000  →  admin / admin${RESET}"
  echo "     ${CYAN}Dashboard: Dashboards → Expo Controller${RESET}"
  echo
  echo "  ${BOLD}3. Verify production app${RESET}"
  echo "       curl -s -H 'Host: demo.example.com' http://localhost:8080/"
  echo "       # expected: PRODUCTION"
  echo
  echo "  ${BOLD}4. Run the demo${RESET} (start screen recording first)"
  echo "       TRAFFIC_GEN=true STEP_DELAY=30 hack/demo-traffic-split.sh"
  echo
  echo "  ${DIM}Teardown:  hack/demo-cluster.sh --teardown${RESET}"
  echo
}

# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------

usage() {
  cat <<'USAGE'
Usage: hack/demo-cluster.sh [--scrape-interval <duration>] [--teardown]
                            [-a|--add-experiment <name> [--replicas <n>]]
                            [-d|--delete-experiment <name>]
                            [-h|--help]

Bootstraps a k3d cluster for the Expo traffic-split demo: nginx ingress on
host port 8080, kube-prometheus-stack with Grafana, the Expo controller, the
production baseline app, and the Grafana dashboard.

Options:
  --scrape-interval <duration>    how often Prometheus scrapes the metrics,
                                  e.g. 5s, 10s or 1m (default: 5s)
  --teardown                      remove the cluster
  -a|--add-experiment <name>      add a canary Experiment named
                                  experiment-dyn-<name> with 5% traffic, a 1h TTL
                                  and branch feature/<name>
  --replicas <n>                  pods of the added Experiment (default: 1);
                                  needs --add-experiment
  -d|--delete-experiment <name>   delete experiment-dyn-<name>; the controller
                                  removes its resources

  A name that already starts with experiment-dyn- is used as given.
  -h, --help                      show this usage and exit

Variables:
  CLUSTER_NAME      k3d cluster name         (default: expo-demo)
  IMG               controller image tag     (default: localhost/expo:demo)
  SCRAPE_INTERVAL   Prometheus scrape period (default: 5s)
  NAMESPACE         namespace of the demo    (default: expo-demo)
  APP_HOST_HEADER   host of the canary       (default: demo.example.com)
USAGE
}

# add_experiment creates the canary Experiment <name> with the demo's spec.
# Its host is the demo host, which the production Ingress serves, so only one
# Experiment can route to it at a time.
add_experiment() {
  local name="$1" branch="$2" replicas="$3"
  step "Adding Experiment ${name} in ${NAMESPACE}"
  kubectl create namespace "${NAMESPACE}" --dry-run=client -o yaml | kubectl apply -f -
  kubectl apply -f - <<EOF
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: ${name}
  namespace: ${NAMESPACE}
spec:
  branch: feature/${branch}
  workloadType: Deployment
  replicas: ${replicas}
  image: nginx:stable-alpine
  traffic: split
  trafficPercent: 5
  host: ${APP_HOST_HEADER}
  ttl: "1h"
  config:
    LOG_LEVEL: info
  enabled: true
EOF
  ok "added ${name}; watch it with: kubectl get experiment ${name} -n ${NAMESPACE}"
}

# delete_experiment removes the Experiment <name>. The controller removes the
# resources it created, and the Experiment waits for that before it goes.
delete_experiment() {
  local name="$1"
  step "Deleting Experiment ${name} in ${NAMESPACE}"
  kubectl delete experiment "${name}" -n "${NAMESPACE}" --ignore-not-found
  ok "deleted ${name}"
}

# check_experiment_name accepts a Kubernetes object name: lowercase letters,
# digits and '-', starting and ending with a letter or digit, at most 63 long.
check_experiment_name() {
  local name="$1"
  [[ "${name}" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ && ${#name} -le 63 ]] \
    || die "Experiment name must be a lowercase DNS label up to 63 characters, got '${name}'"
}

# experiment_name returns the Experiment name for an argument: the argument with
# the experiment-dyn- prefix, added when it is missing.
experiment_name() {
  case "$1" in
    experiment-dyn-*) printf '%s\n' "$1" ;;
    *) printf 'experiment-dyn-%s\n' "$1" ;;
  esac
}

main() {
  local add_name="" delete_name="" replicas="1" replicas_given=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      -h|--help)
        usage
        exit 0
        ;;
      -a|--add-experiment)
        [[ $# -ge 2 ]] || die "--add-experiment needs an Experiment name"
        add_name="$2"
        shift
        ;;
      -d|--delete-experiment)
        [[ $# -ge 2 ]] || die "--delete-experiment needs an Experiment name"
        delete_name="$2"
        shift
        ;;
      --replicas)
        [[ $# -ge 2 ]] || die "--replicas needs a number of pods"
        replicas="$2"
        replicas_given=1
        shift
        ;;
      --teardown)
        check_deps
        teardown
        exit 0
        ;;
      --scrape-interval)
        [[ $# -ge 2 ]] || die "--scrape-interval needs a duration, e.g. 5s"
        SCRAPE_INTERVAL="$2"
        shift
        ;;
      *)
        usage >&2
        die "Unknown option: $1"
        ;;
    esac
    shift
  done

  [[ "${SCRAPE_INTERVAL}" =~ ^[0-9]+(ms|s|m|h)$ ]] \
    || die "SCRAPE_INTERVAL must be a Prometheus duration such as 5s, got ${SCRAPE_INTERVAL}"

  if [[ -n "${add_name}" && -n "${delete_name}" ]]; then
    die "Give either --add-experiment or --delete-experiment, not both"
  fi
  [[ "${replicas}" =~ ^[1-9][0-9]*$ ]] \
    || die "--replicas must be a positive whole number, got ${replicas}"
  if [[ -n "${replicas_given}" && -z "${add_name}" ]]; then
    die "--replicas needs --add-experiment"
  fi
  if [[ -n "${add_name}" || -n "${delete_name}" ]]; then
    [[ -f "${KUBECONFIG}" ]] || die "No kubeconfig at ${KUBECONFIG}; run hack/demo-cluster.sh first"
    command -v kubectl &>/dev/null || die "kubectl not found"
    local full
    if [[ -n "${add_name}" ]]; then
      full="$(experiment_name "${add_name}")"
      check_experiment_name "${full}"
      add_experiment "${full}" "${full#experiment-dyn-}" "${replicas}"
    else
      full="$(experiment_name "${delete_name}")"
      check_experiment_name "${full}"
      delete_experiment "${full}"
    fi
    exit 0
  fi

  echo
  echo "${BOLD}Expo Demo Cluster Setup${RESET}"
  echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
  echo "  Cluster:          ${CLUSTER_NAME}"
  echo "  Image:            ${IMG}"
  echo "  prometheus-stack: ${KUBE_PROM_VERSION}"
  echo "  ingress-nginx:    ${INGRESS_NGINX_VERSION}"
  echo "  scrape interval:  ${SCRAPE_INTERVAL}"
  echo "  KUBECONFIG:       ${KUBECONFIG}"
  echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"

  trap cleanup_workdir EXIT

  check_deps
  start_podman_service
  create_cluster
  add_helm_repos
  install_ingress_nginx
  install_monitoring
  build_and_load_expo
  install_expo
  enable_expo_metrics
  deploy_production_app
  import_grafana_dashboard
  print_instructions
}

main "$@"
