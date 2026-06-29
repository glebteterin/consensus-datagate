#!/usr/bin/env bash
#
# Build the pr-approver Docker image with docker buildx.
#
# Usage:
#   cmd/pr-approver/build.sh            # build and load into local docker
#   PUSH=1 cmd/pr-approver/build.sh     # build and push to the registry
#   IMAGE=myreg/pr-approver TAG=v1 ...  # override image name / tag

set -euo pipefail

# Repository root (two levels up from this script: cmd/pr-approver/).
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

AGENT="pr-approver"
IMAGE="${IMAGE:-ghcr.io/glebteterin/${AGENT}}"
TAG="${TAG:-latest}"
output_flag="${PUSH:+--push}"; output_flag="${output_flag:---load}"

echo ">> building ${IMAGE}:${TAG}"
docker buildx build \
  --platform linux/amd64 \
  --file "${repo_root}/Dockerfile" \
  --build-arg "AGENT=${AGENT}" \
  --tag "${IMAGE}:${TAG}" \
  "${output_flag}" \
  "${repo_root}"
