#!/usr/bin/env bash
# Runs inside the emulator container (started by scripts/e2e-emulator.sh). Boots the AVD,
# installs ntfy (UnifiedPush distributor, pointed at the e2e ntfy server) and the StavStore debug
# APK, launches StavStore, waits until it registered its push endpoint (creates /e2e/push-ready
# for the host, which then publishes the catalog app), waits for the push-triggered silent update
# and exports the app databases, logcat and a screenshot to /e2e.
set -euo pipefail
export ANDROID_ADB_SERVER_PORT=5199
emulator -avd e2e -no-window -no-audio -no-boot-anim -gpu swiftshader_indirect -no-snapshot -no-metrics \
  -port 5584 >/e2e/emulator.log 2>&1 &
A=(adb -s emulator-5584)
adb start-server >/dev/null
"${A[@]}" wait-for-device
for _ in $(seq 150); do
  [[ "$("${A[@]}" shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" == 1 ]] && break
  sleep 2
done
echo "booted Android $("${A[@]}" shell getprop ro.build.version.release | tr -d '\r')"
# Wait until the emulator can reach the catalog server through the host (10.0.2.2), otherwise
# the app's first sync at launch fails with ENETUNREACH.
for _ in $(seq 60); do
  "${A[@]}" shell "echo > /dev/tcp/10.0.2.2/${E2E_PORT:-18081}" 2>/dev/null && break
  "${A[@]}" shell ping -c1 -W1 10.0.2.2 >/dev/null 2>&1 && break
  sleep 2
done
# ntfy: install, start once (creates its data dir), then set its default server to the e2e ntfy
# (Settings › Default server; ntfy uses it for UnifiedPush registrations). Needs adb root (AOSP image).
"${A[@]}" root >/dev/null; "${A[@]}" wait-for-device
"${A[@]}" install -r -g /e2e/ntfy.apk
"${A[@]}" shell monkey -p io.heckel.ntfy -c android.intent.category.LAUNCHER 1 >/dev/null
sleep 8
"${A[@]}" shell am force-stop io.heckel.ntfy
d=/data/data/io.heckel.ntfy/shared_prefs
"${A[@]}" shell "mkdir -p $d && cat > $d/MainPreferences.xml" <<XML
<?xml version='1.0' encoding='utf-8' standalone='yes' ?>
<map>
    <string name="DefaultBaseURL">${E2E_NTFY:?}</string>
</map>
XML
"${A[@]}" shell "u=\$(stat -c %u /data/data/io.heckel.ntfy) && chown -R \$u:\$u $d && chmod 660 $d/MainPreferences.xml && restorecon -R $d"
"${A[@]}" shell monkey -p io.heckel.ntfy -c android.intent.category.LAUNCHER 1 >/dev/null
sleep 5
"${A[@]}" shell input keyevent KEYCODE_HOME
"${A[@]}" install -r -g /e2e/app-debug.apk
# Equivalent of the user enabling "Install unknown apps" for StavStore on first use.
"${A[@]}" shell appops set app.stavstore.debug REQUEST_INSTALL_PACKAGES allow
# Pre-install an OLD version of the catalog app with StavStore as installer of record, so the
# app's auto-update must replace it silently (PackageInstaller session, no user action).
if [[ -f /e2e/old.apk ]]; then
  "${A[@]}" install -r -i app.stavstore.debug /e2e/old.apk
  echo "old version: $("${A[@]}" shell dumpsys package "$E2E_PKG" | grep -m1 versionCode | tr -d '\r' | xargs)"
  "${A[@]}" shell dumpsys package "$E2E_PKG" | grep -iE "installer|owner|initiat|packageSource" | tr -d '\r'
fi
"${A[@]}" logcat -c
"${A[@]}" shell monkey -p app.stavstore.debug -c android.intent.category.LAUNCHER 1 >/dev/null
# StavStore registers with ntfy at launch and posts the endpoint (StavPushJob logs "register: HTTP 204").
registered=0
for _ in $(seq 60); do
  "${A[@]}" logcat -d -s StavPush:I | grep -q "register: HTTP 204" && { registered=1; break; }
  sleep 2
done
if [[ $registered == 1 ]]; then
  echo "StavStore registered its push endpoint"
  touch /e2e/push-ready
else
  echo "StavStore did not register a push endpoint"
fi
sleep "${E2E_WAIT:-10}"
if [[ -f /e2e/old.apk ]]; then
  # No sync is forced here: the host publishes the catalog app now, the server pushes, and the
  # push-triggered AUTO sync must auto-update the old version.
  for _ in $(seq 80); do
    sleep 3
    "${A[@]}" shell dumpsys package "$E2E_PKG" | grep -m1 versionCode | grep -qv "versionCode=37 " && break
  done
fi
if [[ -f /e2e/old.apk ]]; then
  "${A[@]}" shell uiautomator dump /sdcard/ui.xml >/dev/null 2>&1 && "${A[@]}" exec-out cat /sdcard/ui.xml > /e2e/ui.xml || true
  echo "after auto-update: $("${A[@]}" shell dumpsys package "$E2E_PKG" | grep -m1 versionCode | tr -d '\r' | xargs)" | tee /e2e/after-update.txt
  "${A[@]}" shell dumpsys package "$E2E_PKG" | grep -m1 installerPackageName | tr -d '\r' | xargs | tee -a /e2e/after-update.txt
fi
"${A[@]}" exec-out run-as app.stavstore.debug sh -c 'cd databases && tar cf - .' > /e2e/db.tar
"${A[@]}" logcat -d > /e2e/logcat.txt
"${A[@]}" exec-out screencap -p > /e2e/screen.png
echo "exported databases, logcat and screenshot to /e2e"
