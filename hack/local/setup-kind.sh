#!/bin/bash
set -e

CLUSTER_NAME="token-factory-cluster"

# Function to check if NVIDIA GPUs are present
has_nvidia_gpu() {
  command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi -L >/dev/null 2>&1
}

# Function to check if nvkind is available
has_nvkind() {
  command -v nvkind >/dev/null 2>&1
}

# Determine which tool to use
if has_nvidia_gpu && has_nvkind; then
  TOOL="nvkind"
  echo "🔥 NVIDIA GPU detected, using nvkind for GPU-enabled cluster"
else
  TOOL="kind"
  echo "📦 Using standard kind cluster (no GPU support)"
fi

# Check if the cluster already exists
if ! kind get clusters | grep -q "^${CLUSTER_NAME}$"; then
  echo "Creating ${TOOL} cluster '${CLUSTER_NAME}'..."

  if [ "$TOOL" = "nvkind" ]; then
    set +e
    nvkind cluster create --name $CLUSTER_NAME --config-template kind-config.yaml
    set -e
  else
    kind create cluster --config kind-config.yaml
  fi
else
  echo "${TOOL} cluster '${CLUSTER_NAME}' already exists."
fi

echo "✅ ${TOOL} cluster is ready."
