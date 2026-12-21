# Adding apps

Apps live in `catalog/apps.yaml`. After editing:

```sh
./dev validate   # checks the file
./dev reload     # running server re-reads it and polls
```

## Fields

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | Android package name. The downloaded APK must have exactly this package. |
| `source` | yes | `github`, `gitlab`, `forgejo`, `fdroid`, `html`, `direct`, `local` |
| `url` | yes (except `local`) | See the per-source table below. |
| `apkFilter` | no | Regex against the asset name or URL. When set, it alone decides which assets qualify; otherwise only `*.apk` names do. |
| `abi` | no | Preferred ABI for per-ABI releases. Default `DEFAULT_ABI` (`arm64-v8a`). Universal APKs are the fallback; other ABIs are ignored. |
| `releaseFilter` | no (`github`, `gitlab`, `forgejo`) | Regex against the release name and tag. When set, it alone decides which releases qualify (the upstream prerelease flag is ignored) and 100 releases are listed instead of 20. For projects that mix channels in one release list, e.g. Brave: `'^Release v'`. |
| `prerelease` | no | Accept pre-releases (GitHub/Forgejo `prerelease`, GitLab upcoming releases, F-Droid release channels). Default `false`. |
| `signer` | no | SHA-256 of the APK signing certificate (lowercase hex; `:` separators allowed). When empty, the first APK's signer is pinned (trust on first use). For APKs that rotate keys (APK Signature Scheme v3.1, e.g. Signal, WhatsApp) it is the certificate effective on `DEVICE_SDK` (default 36), which is what the phone compares. |
| `repoFingerprint` | no (`fdroid` only) | Pin for a third-party F-Droid repo's index key. Built in for f-droid.org and IzzyOnDroid. |
| `versionRegex` | no (`html` only) | Regex with one capture group that pulls a version out of each link; the highest version wins. |
| `allowDowngrade` | no | Publish even if the versionCode isn't higher. |
| `disabled` | no | Keep the entry but stop polling and publishing it. |
| `name`, `summary`, `description`, `icon`, `license`, `author`, `website`, `categories` | no | Override the metadata shown in the app. `icon` is an image URL. |

## Sources

| `source` | `url` | Notes |
|---|---|---|
| `github` | `https://github.com/<owner>/<repo>` | Releases API. Uses `GITHUB_TOKEN`. Repeat checks use conditional requests, which don't count against the rate limit. |
| `gitlab` | `https://gitlab.com/<group>/<project>` (self-hosted too) | Release asset links, plus `/uploads/…apk` links in release notes. Token via `HOST_TOKENS`. |
| `forgejo` | `https://codeberg.org/<owner>/<repo>` (any Forgejo/Gitea) | Release assets. Token via `HOST_TOKENS`. |
| `fdroid` | Repo address (`https://example.org/fdroid/repo`), `https://f-droid.org/packages/<id>/`, or `https://apt.izzysoft.de/fdroid/index/apk/<id>` | Verified index-v2. Highest versionCode with a compatible ABI wins. The signer and hash must match the upstream index. |
| `html` | Page containing APK links | Collects `href`/`src` links plus bare `…apk` URLs. Use `apkFilter` and `versionRegex` to pin the right link. |
| `direct` | Fixed APK URL | Changes are detected through `ETag`/`Last-Modified`/`Content-Length`, and through the file hash. |
| `local` | — | Picks the newest file in `/data/local/` whose name starts with `id` (or matches `apkFilter`). |

## Examples

```yaml
apps:
  - id: app.organicmaps
    source: github
    url: https://github.com/organicmaps/organicmaps
    apkFilter: 'web-release\.apk$'

  - id: org.mian.gitnex
    source: forgejo
    url: https://codeberg.org/gitnex/GitNex

  - id: org.fdroid.fdroid
    source: fdroid
    url: https://f-droid.org/packages/org.fdroid.fdroid/

  - id: com.example.app
    source: html
    url: https://example.com/download
    apkFilter: 'example-[0-9.]+\.apk$'
    versionRegex: 'example-([0-9.]+)\.apk'
    signer: 'aa:bb:...'   # 64 hex chars
```

## Finding the signer

- **Before adding the app:** leave `signer` empty. After the first poll, `/status` and the log line `pinning signer (trust on first use)` show it. Copy it into the catalog to make the pin explicit.
- **From an APK on disk** (prints package, version, ABIs and the effective signer for `DEVICE_SDK`):
  ```sh
  docker compose --profile dev run --rm -T -v /path/to/dir:/apks:ro dev go run ./cmd/stavstore inspect /apks/app.apk
  ssh apps1.lan docker exec stavstore /stavstore inspect /data/repo/<id>_<versionCode>.apk   # production
  ```
  Prefer this over `apksigner --print-certs`: for key-rotating APKs `apksigner` lists both the old (v3.0) and the rotated (v3.1) certificate; the pin must be the one `inspect` prints.
- **Check it against the publisher** when they publish one (e.g. Signal lists its pre-rotation certificate `29:F3:4E:5F:…:BA:26` on signal.org/android/apk; the rotated v3.1 key is signed by it in the APK's lineage).

## Catalog apps (2026-12-07)

| App | Source | Why this source | Signer (Android 16) |
|---|---|---|---|
| Brave (`com.brave.browser`) | GitHub `brave/brave-browser`, `releaseFilter '^Release v'`, `BraveMonoarm64.apk` | Official; stable channel only; no Play services needed | `9c2db705…bf18ac` (DN "Chris Lacy / Digital Ashes", Brave's key since Link Bubble) |
| WhatsApp (`com.whatsapp`) | direct `https://www.whatsapp.com/android/current/WhatsApp.apk` | Official APK; WhatsApp has no GitHub releases | `fb920d38…f4a6c2` (v3.1; v3.0 `3987d043…ce5d44`) |
| WireGuard (`com.wireguard.android`) | html `https://download.wireguard.com/android-client/` | Official APKs; the GitHub repo publishes none | `84a13fa2…3d4127` |

| Bitwarden (`com.x8bit.bitwarden`) | github bitwarden/android, tags `*-bwpm` (not the Authenticator's `*-bwa`), asset `com.x8bit.bitwarden-fdroid.apk` | F-Droid build: no Play services / Firebase (the other asset, `com.x8bit.bitwarden.apk`, has them) | `de6ec914…171c90` (same as Bitwarden's F-Droid repo) |
| Proton Pass (`proton.android.pass`) | direct `https://proton.me/download/PassAndroid/ProtonPass-Android.apk` | Official APK (all ABIs), `nogms` build: no Play services / Firebase (Sentry SDK included); GitHub releases have no APKs; f-droid.org's `proton.android.pass.fdroid` is F-Droid-built and F-Droid-signed (separate app) | `dcc9439e…d5b853` (matches proton.me `assetlinks.json`; added 2026-12-07) |
| Proton Mail (`ch.protonmail.android`) | github ProtonMail/android-mail, asset `ProtonMail-<ver>_<code>.apk` | Proton's only published APK (no f-droid.org build, no direct APK). Includes Play services / Firebase (FCM push) and Sentry: no push notifications without Play services | `dcc9439e…d5b853` (Proton's key, matches proton.me `assetlinks.json`; added 2026-12-07) |
| ntfy (`io.heckel.ntfy`) | github binwiederhier/ntfy-android, asset `ntfy-*-fdroid-release.apk` (prereleases skipped) | F-Droid flavor: no Firebase; UnifiedPush distributor | `6e145d7a…67489d` (same key on the release's play APK) |
| LocalSend (`org.localsend.localsend_app`) | github localsend/localsend, asset `LocalSend-*-android-arm64v8.apk` | Not the `*-google-play.apk` (other build, other key) | `3220c353…44e1d6` (same on v1.17.0 and v1.19.0) |
| Molly (`im.molly.app`) | github mollyim/mollyim-android, asset `Molly-v*-N.apk` (prereleases skipped) | Developer's releases; UnifiedPush via MollySocket ([MOLLY.md](MOLLY.md)) | `6aa80fdf…700886` (matches the Molly README) |
| Breezy Weather (`org.breezyweather`) | github breezy-weather/breezy-weather, asset `breezy-weather-arm64-v8a-v*_standard.apk` | Developer's recommended `standard` flavor; per-ABI arm64 | `29d435f7…dc269d8` (matches the Breezy README) |
| Fossify Calendar (`org.fossify.calendar`) | github FossifyOrg/Calendar, asset `calendar-N-foss-release.apk` | Developer's releases; `foss` build | `affdb124…6ff292` (same on 1.11.0 and 1.12.2; not published by Fossify) |
| Home Assistant (`io.homeassistant.companion.android.minimal`) | github home-assistant/android, asset `app-minimal-release.apk` (prereleases = betas, skipped) | `minimal` flavor: no Play services / Firebase / Sentry. Separate package from the Play `full` build (`io.homeassistant.companion.android`, same key), so the two can't update each other | `11194ba8…4daa5a` (matches `assetlinks.json` on my.home-assistant.io; added 2026-12-07) |
| F-Droid (`org.fdroid.fdroid`) | fdroid `https://f-droid.org/packages/org.fdroid.fdroid/` | Official, verified index | `43238d51…a9c9ccab` (f-droid.org key) |
| StavMail (`com.stavmail.mail`, foss) | local, files `com.stavmail.mail-*.apk` pushed by stavmail's `docker/android/publish-stavstore` | Own app; no Google code | `243f53fc…b7b996` |
| StavMail v5 (Google push) (`com.stavmail.mail.play`) | local, files `com.stavmail.mail.play-*.apk` (same script) | Own app's `play` flavor: VibeOS v5 look everywhere, FCM; dropped 2026-12-06, back 2026-12-20 | `243f53fc…b7b996` |
| stavfido2 (`org.stavkey.fido2`) | local, files `org.stavkey.fido2-*.apk` pushed by `publish-stavstore` in github.com/sfilargi/stavfido2 | Own app (NFC FIDO2 Credential Manager provider); no Google code | `cdcd125e…93f723` (`stavfido2-release.keystore`, created 2026-12-05) |

Removed: Signal (`org.thoughtcrime.securesms`), 2026-12-06 (owner request). Removing an entry drops the app from the index on the next publish; its APKs stay in `data/repo/`.

WhatsApp's APK has no PNG launcher icon, so it shows without an icon unless `icon:` is set.

## Importing from Obtainium

1. In Obtainium, go to Settings → Export and copy the JSON into the repo, e.g. `obtainium-export.json`. Don't commit it.
2. Convert it:
   ```sh
   ./dev go run ./cmd/stavstore import-obtainium /src/obtainium-export.json > /tmp/imported.yaml
   ```
   This converts GitHub, GitLab, Codeberg/Forgejo, F-Droid/IzzyOnDroid, HTML and direct-link apps. It maps `apkFilterRegEx`, `includePrereleases`, `customLinkFilterRegex` and `versionExtractionRegEx`.
3. Apps it can't map are listed on stderr: Play Store, APKMirror, inverted filters and the like.
4. Paste the `apps:` entries into `catalog/apps.yaml`, then run `./dev validate`.
