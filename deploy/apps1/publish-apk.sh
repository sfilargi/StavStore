#!/usr/bin/env bash
# Publish a signed StavStore APK (e.g. from a GitHub Release) through the catalog on apps1:
# copies it into data/local as app.stavstore-<name>.apk (source: local matches the app id prefix) and polls.
#   deploy/apps1/publish-apk.sh out/StavStore-0.7.8-stav.1.apk
set -euo pipefail
apk="${1:?usage: publish-apk.sh <apk>}"
[[ -f "$apk" ]] || { echo "no such APK: $apk" >&2; exit 1; }
H="${APPS1:-apps1.lan}"
D=/tank/apps/apps1/stavstore
name="app.stavstore-$(basename "$apk")"
scp -q "$apk" "$H:$D/data/local/.$name.part"
ssh "$H" "mkdir -p $D/data/local && mv $D/data/local/.$name.part $D/data/local/$name && sudo kill -USR1 \"\$(docker inspect -f '{{.State.Pid}}' stavstore)\" && echo 'published $name; poll triggered'"
