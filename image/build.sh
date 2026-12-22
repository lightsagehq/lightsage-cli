#!/usr/bin/env bash
# Usage: image/build.sh [--local|--push]
#   --local  build for this machine's arch only and load into the local Docker
#   --push   build linux/amd64 and linux/arm64 and push to the registry
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
version="$(sed -n 's/^const devTag = "\(.*\)"$/\1/p' "$here/../internal/local/runner/docker/image.go")"
[ -n "$version" ] || { echo "image/build.sh: no devTag in internal/local/runner/docker/image.go" >&2; exit 1; }
image="${LIGHTSAGE_IMAGE:-ghcr.io/lightsagehq/lightsage-runtime:$version}"

mode="${1:---local}"
case "$mode" in
  --local)
    docker build -t "$image" "$here"
    ;;
  --push)
    docker buildx build --platform linux/amd64,linux/arm64 -t "$image" --push "$here"
    ;;
  *)
    echo "usage: $0 [--local|--push]" >&2
    exit 2
    ;;
esac
echo "$image"
