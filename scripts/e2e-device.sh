#!/usr/bin/env bash
# Runs inside the emulator container (started by scripts/e2e-emulator.sh). Boots the AVD,
# installs the StavStore debug APK, launches it, waits for the first repo sync and exports
# the app databases, logcat and a screenshot to /e2e.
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
sleep "${E2E_WAIT:-75}"
if [[ -f /e2e/old.apk ]]; then
  # Run the app's periodic sync job now (as Android would later); an AUTO sync is what
  # triggers auto-update of installed apps.
  job=1  # Constants.JOB_ID_SYNC
  "${A[@]}" shell cmd jobscheduler run -f app.stavstore.debug "$job" || true
  for _ in $(seq 40); do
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
