#!/usr/bin/env bash
# Build the signed StavStore release APK and publish it through the running catalog server.
# Requires: secrets/stavstore-release.jks + secrets/keystore.env (scripts/gen-keystore.sh)
#           app/stavstore.properties (repo.url / repo.fingerprint / repo.user / repo.pass)
set -euo pipefail
cd "$(dirname "$0")/.."
[[ -f secrets/keystore.env ]] || { echo "missing secrets/keystore.env (run scripts/gen-keystore.sh)" >&2; exit 1; }
[[ -f app/stavstore.properties ]] || { echo "missing app/stavstore.properties (see docs/OPERATIONS.md)" >&2; exit 1; }
export UID GID="$(id -g)"
docker compose --profile android run --rm -T --env-file secrets/keystore.env android \
  ./gradlew --no-daemon :app:assembleRelease
apk="$(ls -t app/app/build/outputs/apk/release/*.apk | head -1)"
[[ -n "$apk" ]] || { echo "no release APK produced" >&2; exit 1; }
mkdir -p out
dest="out/app.stavstore-$(date +%Y%m%d%H%M%S).apk"
cp "$apk" "$dest"
echo "built $dest"
if docker compose ps --status running catalog | grep -q catalog; then
  docker compose cp "$dest" catalog:/data/local/
  docker compose kill -s SIGUSR1 catalog >/dev/null
  echo "copied into catalog:/data/local and triggered a poll"
else
  echo "catalog is not running; copy $dest into /data/local of the catalog volume manually"
fi
