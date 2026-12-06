#!/usr/bin/env bash
# Generate the StavStore app release keystore inside the Android build container.
# Output (gitignored): secrets/stavstore-release.jks, secrets/keystore.env
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ -e secrets/stavstore-release.jks ]]; then
  echo "secrets/stavstore-release.jks already exists; refusing to overwrite (it signs every installed StavStore)." >&2
  exit 1
fi
export UID GID="$(id -g)"
pass="$(docker compose --profile android run --rm -T android sh -c 'head -c 32 /dev/urandom | base64 | tr -dc A-Za-z0-9 | head -c 32')"
docker compose --profile android run --rm -T -w /src android keytool -genkeypair -v \
  -keystore secrets/stavstore-release.jks -storetype PKCS12 -alias stavstore \
  -keyalg RSA -keysize 4096 -validity 10950 \
  -storepass "$pass" -keypass "$pass" -dname "CN=StavStore, O=StavStore" >/dev/null
umask 077
cat > secrets/keystore.env <<ENV
STAV_KEYSTORE_PASSWORD=$pass
STAV_KEY_ALIAS=stavstore
ENV
chmod 600 secrets/stavstore-release.jks secrets/keystore.env
echo "Created secrets/stavstore-release.jks and secrets/keystore.env. Back both up offline."
