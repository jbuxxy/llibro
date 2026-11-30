#!/usr/bin/env bash
# Run a go command in a golang container (no Go install needed on the host).
# Module and build caches live in named volumes so repeat runs are fast.
# Tests use the same minimal ffmpeg the image ships (built once from the
# Dockerfile's ffmpeg stage into .cache/ffmpeg).
#   scripts/go.sh test ./...
#   scripts/go.sh mod tidy
set -euo pipefail
cd "$(dirname "$0")/.."
if [ ! -x .cache/ffmpeg/ffmpeg ]; then
  docker build -q -f deploy/Dockerfile --target ffmpeg -t llibro-ffmpeg:dev . >/dev/null
  mkdir -p .cache/ffmpeg
  id=$(docker create llibro-ffmpeg:dev)
  docker cp "$id:/out/bin/ffmpeg" .cache/ffmpeg/
  docker cp "$id:/out/bin/ffprobe" .cache/ffmpeg/
  docker rm "$id" >/dev/null
fi
# New named volumes are root-owned; hand them to the calling user once.
docker run --rm -v llibro-gomod:/gomod -v llibro-gocache:/gocache golang:1.27-alpine \
  sh -c "[ \"\$(stat -c %u /gomod)\" = $(id -u) ] || chown $(id -u):$(id -g) /gomod /gocache"
exec docker run --rm \
  -u "$(id -u):$(id -g)" -e HOME=/tmp -e GOFLAGS=-buildvcs=false \
  -e GOMODCACHE=/gomod -e GOCACHE=/gocache \
  ${LLIBRO_TEST_PG_HOST:+-e LLIBRO_TEST_PG_HOST="$LLIBRO_TEST_PG_HOST"} \
  ${DOCKER_NETWORK:+--network "$DOCKER_NETWORK"} \
  -v llibro-gomod:/gomod -v llibro-gocache:/gocache \
  -v "$PWD":/src -w /src -e PATH=/src/.cache/ffmpeg:/usr/local/go/bin:/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
  golang:1.27-alpine go "$@"
