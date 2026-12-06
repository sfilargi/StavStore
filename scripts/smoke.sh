#!/usr/bin/env bash
# Live smoke test: polls real upstreams (GitHub, Codeberg, IzzyOnDroid, F-Droid) with
# scripts/smoke-catalog.yaml into a throwaway volume, serves it with basic auth, and checks
# endpoints and index signatures (jarsigner, in the dev container).
set -euo pipefail
cd "$(dirname "$0")/.."
export UID GID="$(id -g)"
vol=stavstore-smoke; name=stavstore-smoke-srv; port=18080
cleanup() { docker rm -f "$name" >/dev/null 2>&1 || true; docker volume rm -f "$vol" >/dev/null 2>&1 || true; }
trap cleanup EXIT
cleanup
docker compose build -q catalog
docker compose --profile dev build -q dev
cat_mount=(-v "$PWD/scripts/smoke-catalog.yaml:/catalog/apps.yaml:ro")
env=(-e PUBLIC_URL=http://localhost:$port -e REPO_USER=smoke -e REPO_PASS=smoke-pass ${GITHUB_TOKEN:+-e GITHUB_TOKEN})

echo "== poll 1"; docker run --rm -v $vol:/data "${cat_mount[@]}" "${env[@]}" stavstore-catalog:latest poll-once 2>&1 | grep -E "published|cycle done|level=(WARN|ERROR)" || true
echo "== poll 2 (expect published=0, conditional requests)"; docker run --rm -v $vol:/data "${cat_mount[@]}" "${env[@]}" stavstore-catalog:latest poll-once 2>&1 | grep "cycle done"

docker run -d --name $name -p 127.0.0.1:$port:8080 -v $vol:/data "${cat_mount[@]}" "${env[@]}" stavstore-catalog:latest >/dev/null
for _ in $(seq 20); do curl -fs http://127.0.0.1:$port/healthz >/dev/null && break; sleep 0.5; done
fail=0
check() { local want=$1; shift; local got; got=$(curl -s -o /dev/null -w '%{http_code}' "$@"); [[ $got == "$want" ]] && echo "ok   $want ${*: -1}" || { echo "FAIL got $got want $want ${*: -1}"; fail=1; }; }
B=http://127.0.0.1:$port
check 200 $B/healthz
check 401 $B/fdroid/repo/index-v1.jar
check 200 -u smoke:smoke-pass $B/fdroid/repo/index-v1.jar
check 200 -u smoke:smoke-pass $B/fdroid/repo/entry.jar
check 200 -u smoke:smoke-pass $B/status
check 200 $B/fdroid/repo/icons-480/org.fossify.math.png

tmp=$(mktemp -d); trap 'cleanup; rm -rf "$tmp"' EXIT
curl -s -u smoke:smoke-pass -o "$tmp/index-v1.jar" $B/fdroid/repo/index-v1.jar
curl -s -u smoke:smoke-pass -o "$tmp/entry.jar" $B/fdroid/repo/entry.jar
docker run --rm -v "$tmp:/w:ro" stavstore-go-dev:latest sh -c \
  'for j in /w/index-v1.jar /w/entry.jar; do jarsigner -verify "$j" | grep -q "jar verified" && echo "ok   jarsigner $j" || { echo "FAIL jarsigner $j"; exit 1; }; done' || fail=1
exit $fail
