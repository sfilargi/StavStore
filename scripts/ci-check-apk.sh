#!/usr/bin/env bash
# Verify the signed release APK and describe it. Runs inside the android build container (cwd /src).
# Usage: scripts/ci-check-apk.sh <apk> [expected-tag]
# Prints KEY=VALUE lines: version_name, version_code, cert_sha256.
set -euo pipefail
apk="$1"; tag="${2:-}"
bt="$(ls -d /opt/android-sdk/build-tools/*/ | sort -V | tail -1)"
badging="$("$bt/aapt2" dump badging "$apk")"
pkg="$(sed -nE "s/^package: name='([^']+)'.*/\1/p" <<<"$badging")"
vname="$(sed -nE "s/^package: .*versionName='([^']+)'.*/\1/p" <<<"$badging")"
vcode="$(sed -nE "s/^package: .*versionCode='([^']+)'.*/\1/p" <<<"$badging")"
[[ "$pkg" == app.stavstore ]] || { echo "unexpected package '$pkg'" >&2; exit 1; }
if [[ -n "$tag" && "$tag" != "v$vname" ]]; then
  echo "tag $tag does not match versionName $vname (expected tag v$vname); bump stavRevision in app/app/build.gradle.kts" >&2
  exit 1
fi
certs="$("$bt/apksigner" verify --verbose --print-certs "$apk")"
grep -q "Verified using v2 scheme (APK Signature Scheme v2): true" <<<"$certs" || { echo "$certs" >&2; echo "APK not v2-signed" >&2; exit 1; }
grep -qx "Number of signers: 1" <<<"$certs" || { echo "expected exactly one signer" >&2; exit 1; }
cert="$(sed -nE 's/^V2 Signer: certificate SHA-256 digest: ([0-9a-f]{64})$/\1/p' <<<"$certs")"
[[ -n "$cert" ]] || { echo "could not read signer certificate digest" >&2; exit 1; }
echo "version_name=$vname"
echo "version_code=$vcode"
echo "cert_sha256=$cert"
