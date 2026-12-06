#!/usr/bin/env bash
# Regenerate the server-produced repo index used by the app's StavStoreIndexTest.
set -euo pipefail
cd "$(dirname "$0")/.."
export UID GID="$(id -g)"
docker compose --profile dev run --rm -T -e STAVSTORE_EXPORT_FIXTURE=/src/app/app/src/test/resources/stavstore \
  dev go test -count=1 -run TestExportClientFixture ./internal/poller/
ls -la app/app/src/test/resources/stavstore
