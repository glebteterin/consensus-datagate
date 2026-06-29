#!/usr/bin/env bash

set -euo pipefail

# Repository root (two levels up from this script: cmd/pr-approver/).
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

AGENT="pr-approver"
IMAGE="${IMAGE:-ghcr.io/glebteterin/${AGENT}}"
TAG="${TAG:-latest}"
output_flag="--push"

echo ">> building ${IMAGE}:${TAG}"
docker buildx build \
  --platform linux/amd64 \
  --file "${repo_root}/Dockerfile" \
  --build-arg "AGENT=${AGENT}" \
  --tag "${IMAGE}:${TAG}" \
  "${output_flag}" \
  "${repo_root}"
