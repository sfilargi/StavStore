#!/usr/bin/env bash
# Emulator end-to-end test (needs /dev/kvm): real catalog server + StavStore debug build in a
# headless Android emulator. Verifies that the app syncs the server's signed index on Android
# (Android's own JAR verifier, fingerprint pin) and lists the catalog app, and that a new version
# arrives by push: a local ntfy server and the ntfy app (UnifiedPush distributor) on the emulator;
# the catalog app is published only after StavStore registered its endpoint, so the server's push
# must trigger the sync and the silent auto-update of the old installed version.
set -euo pipefail
cd "$(dirname "$0")/.."
export UID GID="$(id -g)"
port=18081; nport=18090; vol=stavstore-e2e; srv=stavstore-e2e-srv; ntfy=stavstore-e2e-ntfy; emu=stavstore-e2e-emu
out="$PWD/out/e2e"
NTFY_SERVER_IMAGE=binwiederhier/ntfy:v2.38.3
NTFY_APK_URL=https://github.com/binwiederhier/ntfy-android/releases/download/v1.25.2/ntfy-1.25.2-fdroid-release.apk
NTFY_APK_SHA256=8a1075c0963caa1e0dc404996531bc641cb2b982f92a4bc692d4999f9eb53f39
cleanup() {
  docker rm -f "$emu" "$ntfy" "$srv" >/dev/null 2>&1 || true
  docker volume rm -f "$vol" >/dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup; rm -rf "$out"; mkdir -p "$out"

docker compose build -q catalog
docker build -q -t stavstore-android-emulator:latest -f docker/android-emulator.Dockerfile . >/dev/null
curl -fsSL -o "$out/ntfy.apk" "$NTFY_APK_URL"
echo "$NTFY_APK_SHA256  $out/ntfy.apk" | sha256sum -c --quiet
# no auth, as deployed; push endpoints from the e2e ntfy (plain http on 10.0.2.2, the host as seen by the emulator)
env=(-e PUBLIC_URL=http://10.0.2.2:$port -e PUSH_HOSTS=http://10.0.2.2:$nport)
# The catalog starts empty; scripts/e2e-catalog.yaml is swapped in once the app registered for push.
mkdir -p "$out/catalog"
printf 'repo:\n  name: StavStore e2e\napps: []\n' > "$out/catalog/apps.yaml"
cat=(-v "$out/catalog:/catalog:ro")
fp="$(docker run --rm -v $vol:/data "${env[@]}" stavstore-catalog:latest fingerprint)"
docker run -d --name $srv -p 127.0.0.1:$port:8080 -p 127.0.0.1:$nport:$nport -v $vol:/data "${cat[@]}" "${env[@]}" \
  stavstore-catalog:latest >/dev/null
# ntfy shares the server's network namespace, which also gets 10.0.2.2: the endpoint URL the phone gets
# (http://10.0.2.2:18090/up…) then reaches the same ntfy from the server.
docker run --rm --network container:$srv --cap-add NET_ADMIN alpine:3.22 ip addr add 10.0.2.2/32 dev lo
docker run -d --name $ntfy --network container:$srv $NTFY_SERVER_IMAGE \
  serve --listen-http :$nport --base-url http://10.0.2.2:$nport >/dev/null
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

docker run -d --name $emu --device /dev/kvm --network host -v "$out:/e2e" ${E2E_WAIT:+-e E2E_WAIT} \
  -e E2E_PKG=com.programminghoch10.RotationControl -e E2E_PORT=$port -e E2E_NTFY=http://10.0.2.2:$nport \
  stavstore-android-emulator:latest bash /e2e/e2e-device.sh >/dev/null
docker logs -f $emu &
# The device script creates push-ready once StavStore's endpoint is registered; then publish the
# catalog app (reload + poll): the changed index makes the server push.
for _ in $(seq 300); do
  [[ -f "$out/push-ready" || "$(docker inspect -f '{{.State.Running}}' $emu)" != true ]] && break
  sleep 2
done
if [[ -f "$out/push-ready" ]]; then
  echo "== push endpoints on the server"; docker exec $srv /stavstore push list
  cp scripts/e2e-catalog.yaml "$out/catalog/apps.yaml"
  docker kill -s HUP $srv >/dev/null
fi
rc="$(docker wait $emu)"; sleep 1
[[ "$rc" == 0 ]] || { echo "device script failed ($rc)"; exit 1; }

echo "== server state: $(docker inspect -f '{{.State.Status}} exit={{.State.ExitCode}}' $srv)"
docker logs $srv 2>&1 | grep -E "level=(WARN|ERROR)" | grep -v GITHUB_TOKEN || true
echo "== server requests from the emulator"
docker logs $srv 2>&1 | grep 'msg=http' | grep -v healthz | sed 's/^.*method=/  /; s/ took=.*//' | sort | uniq -c || echo "  (none)"
echo "== push"
docker logs $srv 2>&1 | grep -E 'msg="push sent"|push:' | sed 's/^time=[^ ]* //' || true
grep -E "StavPush" "$out/logcat.txt" | sed 's/^.*StavPush/  StavPush/' | head -10 || true
if [[ -f "$out/push-ready" ]] && docker logs $srv 2>&1 | grep -q 'msg="push sent" endpoints=1 ok=1'; then
  echo "RESULT push: PASS (registered, server pushed after the index changed)"
else
  echo "RESULT push: FAIL"; exit 1
fi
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
