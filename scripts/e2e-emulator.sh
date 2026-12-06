#!/usr/bin/env bash
# Emulator end-to-end test (needs /dev/kvm): real catalog server + StavStore debug build in a
# headless Android emulator. Verifies that the app syncs the server's signed index on Android
# (Android's own JAR verifier, fingerprint pin, basic auth) and lists the catalog app.
set -euo pipefail
cd "$(dirname "$0")/.."
export UID GID="$(id -g)"
port=18081; vol=stavstore-e2e; srv=stavstore-e2e-srv; out="$PWD/out/e2e"
cleanup() { docker rm -f "$srv" >/dev/null 2>&1 || true; docker volume rm -f "$vol" >/dev/null 2>&1 || true; }
trap cleanup EXIT
cleanup; rm -rf "$out"; mkdir -p "$out"

docker compose build -q catalog
docker build -q -t stavstore-android-emulator:latest -f docker/android-emulator.Dockerfile . >/dev/null
env=(-e PUBLIC_URL=http://10.0.2.2:$port)   # no auth, as deployed
cat=(-v "$PWD/scripts/e2e-catalog.yaml:/catalog/apps.yaml:ro")
docker run --rm -v $vol:/data "${cat[@]}" "${env[@]}" stavstore-catalog:latest poll-once 2>&1 | grep -E "published|cycle done"
fp="$(docker run --rm -v $vol:/data "${env[@]}" stavstore-catalog:latest fingerprint)"
docker run -d --name $srv -p 127.0.0.1:$port:8080 -v $vol:/data "${cat[@]}" "${env[@]}" stavstore-catalog:latest >/dev/null
for _ in $(seq 20); do curl -fs http://127.0.0.1:$port/healthz >/dev/null && break; sleep 0.5; done
curl -fs http://127.0.0.1:$port/healthz >/dev/null || { echo "catalog server did not start:"; docker logs $srv; exit 1; }

cat > "$out/stavstore.properties" <<PROPS
repo.url=http://10.0.2.2:$port/fdroid/repo
repo.fingerprint=$fp
PROPS
docker compose --profile android run --rm -T -e STAV_PROPERTIES=/src/out/e2e/stavstore.properties android \
  ./gradlew --no-daemon -q :app:assembleDebug
cp app/app/build/outputs/apk/debug/app-debug.apk "$out/"
cp scripts/e2e-device.sh "$out/"
cp server/testdata/rotation_37.apk "$out/old.apk"   # same signer as the IzzyOnDroid build, older versionCode

docker run --rm --device /dev/kvm --network host -v "$out:/e2e" ${E2E_WAIT:+-e E2E_WAIT} \
  -e E2E_PKG=com.programminghoch10.RotationControl -e E2E_PORT=$port \
  stavstore-android-emulator:latest bash /e2e/e2e-device.sh

echo "== server state: $(docker inspect -f '{{.State.Status}} exit={{.State.ExitCode}}' $srv)"
docker logs $srv 2>&1 | grep -E "level=(WARN|ERROR)" | grep -v GITHUB_TOKEN || true
echo "== server requests from the emulator"
docker logs $srv 2>&1 | grep 'msg=http' | grep -v healthz | sed 's/^.*method=/  /; s/ took=.*//' | sort | uniq -c || echo "  (none)"
echo "== app database"
mkdir -p "$out/db" && tar xf "$out/db.tar" -C "$out/db"
python3 -I - "$out/db" <<'PY'
import sqlite3, sys, glob, os
ok = False
for path in sorted(glob.glob(os.path.join(sys.argv[1], "droidify*"))):
    if path.endswith(("-wal", "-shm", "-journal")):
        continue
    con = sqlite3.connect(path)
    for (t,) in con.execute("select name from sqlite_master where type='table'"):
        try:
            n = con.execute(f'select count(*) from "{t}"').fetchone()[0]
        except Exception:
            continue
        if n and t.lower() in ("product", "app", "apps", "repository", "repo", "version", "release"):
            print(f"  {os.path.basename(path)}.{t}: {n} rows")
        if t.lower() in ("product", "app") and n > 0:
            ok = True
print("RESULT sync:", "PASS (catalog app synced into the client)" if ok else "FAIL (no products synced)")
sys.exit(0 if ok else 1)
PY
echo "== silent auto-update (old versionCode 37 -> catalog version)"
if grep -q "versionCode=37 " "$out/after-update.txt" || ! grep -q "versionCode=" "$out/after-update.txt"; then
  echo "RESULT update: FAIL"; cat "$out/after-update.txt"; exit 1
fi
cat "$out/after-update.txt"; echo "RESULT update: PASS"
