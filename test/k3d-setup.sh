#!/bin/bash
# k3d test cluster setup using podman
# This script creates a local Kubernetes cluster for testing the Expo controller

set -e

CLUSTER_NAME="${1:-expo-test}"
REGISTRY_NAME="${2:-expo-registry}"

echo "Setting up k3d cluster: $CLUSTER_NAME"
echo "Using podman as container runtime"

# Check if k3d is installed
if ! command -v k3d &> /dev/null; then
    echo "ERROR: k3d is not installed"
    exit 1
fi

# Check if podman is installed
if ! command -v podman &> /dev/null; then
    echo "ERROR: podman is not installed"
    exit 1
fi

# Create local registry for podman
echo "Creating local registry for images..."
if ! podman ps -a | grep -q "$REGISTRY_NAME"; then
    podman run -d --name "$REGISTRY_NAME" \
        -p 5000:5000 \
        docker.io/library/registry:2
    sleep 2
    echo "Registry created at localhost:5000"
fi

# Create k3d cluster using podman
echo "Creating k3d cluster with podman..."
k3d cluster create "$CLUSTER_NAME" \
    --runtime=podman \
    --agents=2 \
    --servers=1 \
    --volume /tmp/k3d-test:/var/lib/rancher/k3s/server/manifests \
    --port 8080:80@loadbalancer \
    --port 8443:443@loadbalancer \
    --registry-create "$REGISTRY_NAME" \
    --registry-use "$REGISTRY_NAME"

echo "Waiting for cluster to be ready..."
sleep 5

# Verify cluster is ready
echo "Verifying cluster..."
kubectl cluster-info
kubectl get nodes
kubectl get pods -A

echo ""
echo "✅ Cluster '$CLUSTER_NAME' is ready!"
echo ""
echo "To interact with the cluster, use:"
echo "  kubectl --context=k3d-$CLUSTER_NAME <command>"
echo ""
echo "To delete the cluster, run:"
echo "  k3d cluster delete $CLUSTER_NAME"
echo ""
echo "Registry is available at: localhost:5000"
