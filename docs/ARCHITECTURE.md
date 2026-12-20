# Architecture

```
 upstreams (GitHub, GitLab, Codeberg/Forgejo, F-Droid, IzzyOnDroid, web pages)
        │  conditional GETs (ETag/If-Modified-Since), one token, ≤2 req/host in flight
        ▼
 ┌──────────────── catalog server (Go, Docker) ────────────────┐
 │ poller ─► source.Latest() ─► download ─► apk.Inspect()      │
 │            vet: package id, signer pin, ABI, versionCode    │
 │            ─► /data/repo/<id>_<versionCode>.apk             │
 │ index: index-v1.json/.jar, index-v2.json, entry.json/.jar   │
 │        signed with /data/keys/repo.key (RSA-4096, JAR v1)   │
 │ web:   / (download page), /stavstore.apk, /fdroid/repo/*,   │
 │        /status (auth optional, off in production)           │
 └─────────────────────────────────────────────────────────────┘
        │  HTTPS via apps1 Caddy: apk.lan.stavros.fi (production, LAN/VPN only)
        ▼
 StavStore app (Droid-ify fork) ─ syncs index-v1.jar (verifies fingerprint),
 downloads APKs, checks hash + signer + permissions, installs via PackageInstaller session
```

## Server packages (`server/internal/…`)

| Package | Role |
|---|---|
| `config` | Parses and validates `catalog/apps.yaml` (unknown keys are errors) and the environment. |
| `source` | One implementation per source type, plus the shared `Fetcher`. The `Fetcher` sends conditional requests, caches bodies in SQLite, caps in-flight requests per host, and blocks a host until the reset time after a 403/429. |
| `apk` | Manifest parsing (`avast/apkparser`) and v1/v2/v3 signature verification (`avast/apkverifier`). Also native ABIs and a best-effort launcher icon. |
| `store` | SQLite at `/data/state.db`: HTTP cache, app state (pinned signer, metadata, last error), published versions, processed-asset keys, upstream repo pins, push endpoints. |
| `index` | F-Droid index v1/v2 builders, JAR signer/verifier (`smallstep/pkcs7`), atomic publish. |
| `poller` | The poll → vet → publish pipeline, icon selection, pruning (`KEEP_VERSIONS`), quarantine. |
| `web` | HTTP handlers. |
| `push` | UnifiedPush endpoint validation and delivery ([Push](#push)). |
| `obtainium` | Converts an Obtainium export into catalog YAML. |

## Push

The app gets new versions within seconds of a publish instead of at its next periodic sync (12 h):

1. **Register (app):** at start, StavStore registers with the phone's UnifiedPush distributor (the ntfy app, server `https://ntfy.lan.stavros.fi`). The distributor answers with an endpoint URL, which `StavPushJob` posts to `POST /push/register` (`{"endpoint": "…"}`). Re-registered at most daily; a changed endpoint replaces the old one (`/push/unregister`).
2. **Store (server):** the endpoint must be on an allowed origin (`PUSH_HOSTS`, default `ntfy.lan.stavros.fi` = `https://ntfy.lan.stavros.fi` only; `off` disables push). At most 100 endpoints (`push.MaxEndpoints`); further new ones get 503. Table `push_endpoints` in `state.db`.
3. **Push (server):** after a poll cycle that changed the index (`Poller.OnIndexChanged`), the server POSTs the body `sync` (`TTL: 86400`) to every endpoint. No redirects are followed. 404/410 remove the endpoint; so do 10 consecutive failures.
4. **Sync (app):** any message schedules a one-off job (`Constants.JOB_ID_PUSH_SYNC`) running `SyncService.Job`, the periodic job's service: sync, then auto-update. The job uses the auto-sync setting's network/charging conditions; expedited when possible.

The message has no content the app trusts: a forged push only causes a sync, and a sync only accepts the signed, pinned index. Registration is unauthenticated like the rest of the server; the origin allow-list stops it from making the server POST anywhere else. Endpoint URLs are capability URLs for the ntfy topic (whoever has one can push to that phone's StavStore), so the server logs only their origin.

## Pipeline rules

1. **Asset selection:**
   - Only `*.apk` names qualify. When `apkFilter` is set, the filter alone decides; it is matched against the name or the URL.
   - An APK for the preferred ABI (`abi`, default `DEFAULT_ABI=arm64-v8a`) comes first, then universal APKs. APKs for other ABIs are dropped.
2. **Dedup:**
   - Each asset has a stable key, e.g. the GitHub asset id plus its update time, or the F-Droid file hash. A key that was already processed is not downloaded again.
   - A file whose SHA-256 is already published is also skipped.
3. **Vetting:** a failure here moves the APK to `/data/quarantine/` with a `.reason.txt` and shows the error on `/status`. The checks:
   - The signature verifies (v1/v2/v3). An APK with a prepended DEX (the "Janus" exploit) is rejected.
   - The package name equals the catalog `id`.
   - The signer equals `signer` from the catalog, or else the signer pinned on first use (TOFU). A change is reported as `SIGNER CHANGED` and the APK is never published. "Signer" is the certificate effective on `DEVICE_SDK` (default 36): for key-rotating APKs (v3.1) that is the rotated key, which Droid-ify reads from `apkContentsSigners` on the phone.
   - For F-Droid sources, the signer and file hash also match the upstream index entry.
   - `versionCode` is greater than the newest published version, unless `allowDowngrade` is set.
4. **Publish:**
   - Move the APK into the repo and record the version.
   - Keep the newest `KEEP_VERSIONS` versions.
   - Rebuild the indexes only when their content changed. The client therefore re-downloads the index only after real changes.

## Upstream F-Droid repos

`entry.jar` is fetched with a conditional request, and its JAR signature is verified. Its certificate must match the pinned fingerprint. The pin comes from, in order:

1. `repoFingerprint` in the catalog entry;
2. `?fingerprint=` in the URL;
3. the built-in pins for f-droid.org and IzzyOnDroid;
4. trust on first use, stored in `repo_pins`.

`index-v2.json` is downloaded only when the hash in `entry.json` changes. It is checked against that hash and cached in `/data/cache/`. It is then stream-parsed, keeping only the packages in the catalog (f-droid.org's index is ~76 MB).

## Data layout (`/data`, Docker volume `stavstore_stavstore-data`)

| Path | Content |
|---|---|
| `keys/repo.key`, `keys/repo.crt` | Repo signing key and certificate. **Back up.** If lost, the fingerprint changes and the app must be rebuilt. |
| `state.db` | SQLite state. |
| `repo/` | Published repo: APKs, `index-*`, `entry.*`, `icons/`. |
| `local/` | Drop-in APKs for `source: local` (StavStore's own builds). |
| `cache/` | Upstream F-Droid indexes. |
| `quarantine/` | Rejected APKs plus a reason for each. |
| `tmp/` | Downloads in progress. |
| `index.contenthash` | Detects when the index content changed. |

## Client (`app/`)

Droid-ify v0.7.8, added as a squashed git subtree. The StavStore diff is kept minimal:

| File | Change |
|---|---|
| `app/app/build.gradle.kts` | `applicationId app.stavstore`; version `0.7.8-stav.N` and versionCode `780*100+N`; `BuildConfig.STAV_REPO_*` from `app/stavstore.properties`; release signing from `secrets/`. |
| `…/stavstore/StavStoreConfig.kt` | Builds the single default repo, including the basic-auth header. |
| `…/stavstore/StavPush.kt`, `StavPushService.kt`, `StavPushJob.kt`; `AndroidManifest.xml` (the two services); `Droidify.kt` (`StavPush.refresh`), `MainActivity.kt` (`StavPush.setup`); `utility/common/Constants.kt` (job ids 2–4); `gradle/libs.versions.toml` + `build.gradle.kts` (`org.unifiedpush.android:connector` 3.3.6) | [Push](#push). The connector depends only on Tink's Web Push code (vendored in the AAR) and the Kotlin stdlib; the APK has no `com.google.android.gms`/Firebase classes (checked with `dexdump`, 2026-12-05). |
| `…/model/Repository.kt` | `defaultRepositories` returns only the StavStore repo; upstream's list is kept as `upstreamDefaultRepositories` (unused). |
| `…/datastore/Settings.kt` | Defaults: auto-update on, auto-sync on any network, third-party download stats and reproducible-build logs off. |
| `res/values/strings.xml`, launcher icon resources | Label "StavStore", a new icon, and cleartext HTTP allowed in release builds (see DECISIONS.md). |

The client verifies the following, all upstream Droid-ify behaviour:
- the index JAR signer against the pinned fingerprint (`RepositoryUpdater.kt`);
- the APK SHA-256, package, versionCode and signer against the index (`ReleaseFileValidator.kt`);
- that installs use a PackageInstaller session with `USER_ACTION_NOT_REQUIRED` (`SessionInstaller.kt`), so updates of apps StavStore installed are silent.
