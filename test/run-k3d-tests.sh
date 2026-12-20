#!/bin/bash
# k3d test runner - Sets up cluster, deploys controller, and runs e2e tests

set -e

CLUSTER_NAME="${1:-expo-test}"
REGISTRY_NAME="${2:-expo-registry}"
IMG="${3:-localhost:5000/expo:latest}"
CLEANUP="${4:-true}"

echo "=================================================="
echo "Expo Controller k3d Test Suite"
echo "=================================================="
echo "Cluster: $CLUSTER_NAME"
echo "Registry: $REGISTRY_NAME"
echo "Image: $IMG"
echo "Cleanup after tests: $CLEANUP"
echo "=================================================="

# Check dependencies
check_deps() {
  local deps=("k3d" "kubectl" "podman" "go")
  for dep in "${deps[@]}"; do
    if ! command -v "$dep" &> /dev/null; then
      echo "ERROR: $dep is not installed"
      exit 1
    fi
  done
}

# Setup k3d cluster
setup_cluster() {
  echo ""
  echo "1️⃣  Setting up k3d cluster..."

  # Check if cluster already exists
  if k3d cluster list | grep -q "$CLUSTER_NAME"; then
    echo "   Cluster $CLUSTER_NAME already exists, reusing..."
    k3d cluster start "$CLUSTER_NAME" 2>/dev/null || true
  else
    echo "   Creating new cluster $CLUSTER_NAME..."
    ./test/k3d-setup.sh "$CLUSTER_NAME" "$REGISTRY_NAME"
  fi

  # Wait for cluster to be ready
  echo "   Waiting for cluster to be ready..."
  kubectl wait --for=condition=ready node --all --timeout=300s || true
  kubectl get nodes
}

# Build and push controller image
build_controller() {
  echo ""
  echo "2️⃣  Building and pushing controller image..."

  echo "   Building image: $IMG"
  make docker-build IMG="$IMG"

  echo "   Pushing image: $IMG"
  make docker-push IMG="$IMG"
}

# Deploy controller
deploy_controller() {
  echo ""
  echo "3️⃣  Deploying controller..."

  echo "   Installing CRDs..."
  make install

  echo "   Deploying controller..."
  make deploy IMG="$IMG"

  echo "   Waiting for controller to be ready..."
  kubectl rollout status deployment/expo-controller-manager -n expo-system --timeout=300s

  kubectl get deployment -n expo-system
}

# Run e2e tests
run_tests() {
  echo ""
  echo "4️⃣  Running e2e tests..."
  echo ""

  go test -v -tags=e2e ./test/e2e/...
  TEST_RESULT=$?

  return $TEST_RESULT
}

# Cleanup
cleanup() {
  if [ "$CLEANUP" != "true" ]; then
    echo ""
    echo "⏭️  Skipping cleanup (use 'false' as 4th arg to keep cluster)"
    return
  fi

  echo ""
  echo "🧹 Cleaning up..."

  echo "   Undeploying controller..."
  make undeploy || true

  echo "   Uninstalling CRDs..."
  make uninstall || true

  echo "   Deleting cluster..."
  k3d cluster delete "$CLUSTER_NAME" || true

  echo "   Cleaning up registry..."
  podman stop "$REGISTRY_NAME" 2>/dev/null || true
  podman rm "$REGISTRY_NAME" 2>/dev/null || true
}

# Main execution
main() {
  check_deps

  trap cleanup EXIT

  setup_cluster
  build_controller
  deploy_controller
  run_tests

  local exit_code=$?

  if [ $exit_code -eq 0 ]; then
    echo ""
    echo "✅ All tests passed!"
  else
    echo ""
    echo "❌ Tests failed with exit code $exit_code"
  fi

  if [ "$CLEANUP" = "true" ]; then
    cleanup
  else
    echo ""
    echo "📌 Cluster is still running!"
    echo "   To use it: kubectl --context=k3d-$CLUSTER_NAME <command>"
    echo "   To delete: k3d cluster delete $CLUSTER_NAME"
  fi

  exit $exit_code
}

main
