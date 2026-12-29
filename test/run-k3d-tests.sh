#!/bin/bash
# k3d test runner: creates a k3d cluster, deploys the controller, runs the e2e suite,
# and deletes the cluster on exit.
#
# k3s needs cgroup controllers (cpuset) that rootless podman cannot delegate, so the
# cluster runs on rootful podman. Only the podman API service and the k3d commands run
# under sudo; the Go build, the image build and the kubectl/go test calls run as the
# invoking user. Nothing outside this run is changed.
#
# Usage: test/run-k3d-tests.sh [CLUSTER_NAME] [IMAGE] [CLEANUP=true|false]
#
# TRAFFIC_BACKEND=gateway installs Envoy Gateway, runs the controller with
# --traffic-backend=gateway and runs only the specs labelled gateway. The default,
# nginx, runs every other spec.
#
# E2E_FOCUS, a regular expression, runs only the specs whose text matches it.

set -euo pipefail

CLUSTER_NAME="${1:-expo-test}"
IMG="${2:-localhost/expo:k3d}"
# The tag propagation test app; the e2e specs name the same image.
PROPAGATOR_IMG="localhost/expo-propagator:e2e"
CLEANUP="${3:-true}"
TRAFFIC_BACKEND="${TRAFFIC_BACKEND:-nginx}"
# Pinned versions, shared with the CI workflows.
. "$(dirname "$0")/../.github/ci-versions.env"

PODMAN_SOCKET="/run/podman/podman.sock"
DOCKER_HOST_VALUE="unix://${PODMAN_SOCKET}"
WORKDIR="$(mktemp -d)"
export KUBECONFIG="${WORKDIR}/kubeconfig"
SERVICE_PID=""

echo "=================================================="
echo "Expo Controller k3d Test Suite"
echo "=================================================="
echo "Cluster:  ${CLUSTER_NAME}"
echo "Image:    ${IMG}"
echo "Cleanup:  ${CLEANUP}"
echo "Backend:  ${TRAFFIC_BACKEND}"
echo "=================================================="

# k3d talks to the rootful podman API socket.
k3d_root() {
  sudo env DOCKER_HOST="${DOCKER_HOST_VALUE}" k3d "$@"
}

check_deps() {
  local dep
  local deps=(k3d kubectl podman go sudo)
  case "${TRAFFIC_BACKEND}" in
    nginx) ;;
    gateway) deps+=(helm) ;;
    *)
      echo "ERROR: TRAFFIC_BACKEND must be nginx or gateway, got ${TRAFFIC_BACKEND}"
      exit 1
      ;;
  esac
  for dep in "${deps[@]}"; do
    if ! command -v "$dep" &> /dev/null; then
      echo "ERROR: ${dep} is not installed"
      exit 1
    fi
  done
  if ! sudo -n true 2> /dev/null; then
    echo "ERROR: passwordless sudo is required to run podman as root for k3d"
    exit 1
  fi
}

start_podman_service() {
  echo ""
  echo "1️⃣  Starting rootful podman API service..."
  sudo podman system service --time=0 "${DOCKER_HOST_VALUE}" > "${WORKDIR}/podman-service.log" 2>&1 &
  SERVICE_PID=$!
  for _ in $(seq 1 30); do
    if sudo test -S "${PODMAN_SOCKET}"; then
      return 0
    fi
    sleep 1
  done
  echo "ERROR: podman API socket did not appear; see ${WORKDIR}/podman-service.log"
  exit 1
}

create_cluster() {
  echo ""
  echo "2️⃣  Creating k3d cluster ${CLUSTER_NAME}..."
  if k3d_root cluster list 2> /dev/null | grep -q "^${CLUSTER_NAME} "; then
    echo "ERROR: cluster ${CLUSTER_NAME} already exists; delete it or choose another name"
    exit 1
  fi
  # metrics-server is disabled: the tests do not use it, and while its API is
  # unreachable (for example when its image cannot be pulled), Kubernetes
  # cannot finish deleting a namespace, so the suite hangs.
  # Traefik is disabled so ingress-nginx, which the traffic specs install, is the
  # only IngressClass; Expo's canary Ingress carries nginx annotations and names
  # no class.
  k3d_root cluster create "${CLUSTER_NAME}" \
    --agents=2 \
    --servers=1 \
    --no-lb \
    --k3s-arg "--disable=metrics-server@server:*" \
    --k3s-arg "--disable=traefik@server:*" \
    --kubeconfig-update-default=false \
    --kubeconfig-switch-context=false \
    --wait
  # Written as the invoking user, so the kubeconfig is not root-owned.
  k3d_root kubeconfig get "${CLUSTER_NAME}" > "${KUBECONFIG}"
  kubectl wait --for=condition=Ready node --all --timeout=300s
  kubectl get nodes
}

build_and_import_image() {
  echo ""
  echo "3️⃣  Building controller image ${IMG} and importing it into the cluster..."
  make docker-build IMG="${IMG}" CONTAINER_TOOL=podman
  podman save -o "${WORKDIR}/controller.tar" "${IMG}"
  k3d_root image import "${WORKDIR}/controller.tar" -c "${CLUSTER_NAME}"
  if [ "${TRAFFIC_BACKEND}" = "gateway" ]; then
    echo "   Building the tag propagation test app ${PROPAGATOR_IMG}..."
    CGO_ENABLED=0 go build -o "${WORKDIR}/propagator" ./test/images/propagator
    podman build -f test/images/propagator/Dockerfile -t "${PROPAGATOR_IMG}" "${WORKDIR}"
    podman save -o "${WORKDIR}/propagator.tar" "${PROPAGATOR_IMG}"
    k3d_root image import "${WORKDIR}/propagator.tar" -c "${CLUSTER_NAME}"
  fi
}

# The gateway backend needs the HTTPRoute kind before the controller starts, so
# Envoy Gateway, which brings the Gateway API CRDs, is installed first. The filter
# of charts/expo-edge-buckets needs Lua, which is off by default.
install_gateway() {
  [ "${TRAFFIC_BACKEND}" = "gateway" ] || return 0
  echo ""
  echo "🌐 Installing Envoy Gateway ${ENVOY_GATEWAY_VERSION}..."
  helm install eg oci://docker.io/envoyproxy/gateway-helm --version "${ENVOY_GATEWAY_VERSION}" \
    --set config.envoyGateway.extensionApis.enableLua=true \
    --namespace envoy-gateway-system --create-namespace --wait --timeout 10m
  kubectl wait --for=condition=Available deployment/envoy-gateway -n envoy-gateway-system --timeout=300s
}

deploy_controller() {
  echo ""
  echo "4️⃣  Deploying controller (traffic backend: ${TRAFFIC_BACKEND})..."
  make install
  make deploy IMG="${IMG}"
  if [ "${TRAFFIC_BACKEND}" != "nginx" ]; then
    # The Deployment controller updates the object while it rolls out, so a
    # replace can lose the race with a conflict. Each try re-reads the object.
    replaced=false
    for _ in 1 2 3 4 5; do
      if kubectl get deployment expo-controller-manager -n expo-system -o yaml |
        sed "s/--traffic-backend=nginx/--traffic-backend=${TRAFFIC_BACKEND}/" |
        sed -E 's/^( *)- --traffic-backend=(.*)$/&\n\1- --group-edge-isolation/' |
        kubectl replace -f -; then
        replaced=true
        break
      fi
      sleep 3
    done
    ${replaced} || { echo "ERROR: could not set --traffic-backend=${TRAFFIC_BACKEND}"; return 1; }
  fi
  kubectl rollout status deployment/expo-controller-manager -n expo-system --timeout=300s
  kubectl get deployment -n expo-system
  kubectl logs -n expo-system deployment/expo-controller-manager | grep 'Resolved traffic backend' || true
}

run_tests() {
  echo ""
  echo "5️⃣  Running e2e tests against the cluster..."
  local filter='!gateway'
  [ "${TRAFFIC_BACKEND}" = "gateway" ] && filter='gateway'
  E2E_EXTERNAL_CLUSTER=true go test -v -tags=e2e ./test/e2e/ -ginkgo.v -ginkgo.label-filter="${filter}" \
    ${E2E_FOCUS:+-ginkgo.focus="${E2E_FOCUS}"} -timeout 20m
}

cleanup() {
  local status=$?
  trap - EXIT
  if [ "${CLEANUP}" = "true" ]; then
    echo ""
    echo "🧹 Deleting cluster ${CLUSTER_NAME} and stopping podman service..."
    k3d_root cluster delete "${CLUSTER_NAME}" || true
    if [ -n "${SERVICE_PID}" ]; then
      # [p] keeps the pattern from matching this pkill's own sudo parent.
      sudo pkill -f "[p]odman system service --time=0 ${DOCKER_HOST_VALUE}" || true
    fi
    rm -rf "${WORKDIR}"
  else
    echo ""
    echo "📌 Cluster ${CLUSTER_NAME} and the podman service are still running."
    echo "   Use it:   KUBECONFIG=${KUBECONFIG} kubectl get pods -A"
    echo "   Delete:   make k3d-cleanup K3D_CLUSTER=${CLUSTER_NAME}"
  fi
  exit "${status}"
}

main() {
  check_deps
  trap cleanup EXIT

  start_podman_service
  create_cluster
  build_and_import_image
  install_gateway
  deploy_controller

  local result=0
  run_tests || result=$?

  if [ "${result}" -eq 0 ]; then
    echo ""
    echo "✅ All tests passed!"
  else
    echo ""
    echo "❌ Tests failed with exit code ${result}"
  fi
  exit "${result}"
}

main
