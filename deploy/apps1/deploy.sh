#!/usr/bin/env bash
# Deploy the StavStore server image and catalog from this checkout (dev1) to apps1.
#   deploy/apps1/deploy.sh            build image, ship it, sync compose + catalog, restart
#   deploy/apps1/deploy.sh catalog    sync catalog/apps.yaml only, then SIGHUP (reload + poll)
# Image: built here with ./dev build-server, shipped with docker save | docker load, tagged
# localhost/stavstore:current (the previous one is kept as :previous for rollback).
set -euo pipefail
cd "$(dirname "$0")/../.."
H="${APPS1:-apps1.lan}"
D=/tank/apps/apps1/stavstore
scp -q catalog/apps.yaml "$H:$D/catalog/apps.yaml.new"
if [[ "${1:-}" == catalog ]]; then
  ssh "$H" "mv $D/catalog/apps.yaml.new $D/catalog/apps.yaml && sudo kill -HUP \"\$(docker inspect -f '{{.State.Pid}}' stavstore)\" && echo reloaded"
  exit 0
fi
./dev build-server
rev="$(git rev-parse --short HEAD)$(git diff --quiet HEAD -- server docker || echo -dirty)"
docker tag stavstore-catalog:latest "localhost/stavstore:$rev"
docker save "localhost/stavstore:$rev" | ssh "$H" docker load
scp -q deploy/apps1/docker-compose.yml "$H:$D/docker-compose.yml.new"
ssh "$H" bash -s -- "$D" "$rev" <<'REMOTE'
set -euo pipefail
D="$1"; rev="$2"; cd "$D"
ts="$(date +%Y%m%d-%H%M%S)"
if docker image inspect localhost/stavstore:current >/dev/null 2>&1; then
  docker tag localhost/stavstore:current localhost/stavstore:previous
fi
docker tag "localhost/stavstore:$rev" localhost/stavstore:current
[[ -f docker-compose.yml ]] && ! cmp -s docker-compose.yml docker-compose.yml.new && cp -p docker-compose.yml "docker-compose.yml.bak-$ts"
mv docker-compose.yml.new docker-compose.yml
mv catalog/apps.yaml.new catalog/apps.yaml
docker compose up -d --force-recreate
sleep 5
docker compose ps
echo "deployed localhost/stavstore:$rev"
REMOTE
