#!/usr/bin/env bash
# Waits until the flytrap image the trapbench Dockerfiles build on has been published. Flytrap and
# trapbench are released together, and flytrap's image takes a few minutes to build.
#   scripts/wait-flytrap-image.sh [timeout-seconds]
set -euo pipefail
cd "$(dirname "$0")/.."
image=$(sed -n 's/^ARG FLYTRAP_IMAGE=//p' deploy/docker/Dockerfile.release | head -1)
[ -n "$image" ] || { echo "no FLYTRAP_IMAGE in deploy/docker/Dockerfile.release" >&2; exit 1; }
deadline=$(( $(date +%s) + ${1:-1500} ))
until docker manifest inspect "$image" >/dev/null 2>&1; do
  if [ "$(date +%s)" -ge "$deadline" ]; then
    echo "$image is still not published" >&2
    exit 1
  fi
  echo "waiting for $image…"
  sleep 20
done
echo "$image is available"
