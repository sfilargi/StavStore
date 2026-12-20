# Operations

All commands run from the repo root. Everything runs in Docker (`./dev`, `docker compose`); nothing is installed on the host.

Source: public GitHub repo `sfilargi/StavStore` (`git@github.com:sfilargi/StavStore.git`), default branch `main`. CI/CD: GitHub Actions, see [CI/CD](#cicd).

## First-time setup

The production instance on apps1 is already set up: see [DEPLOYMENT.md](DEPLOYMENT.md) for its procedures. The steps below are for a fresh instance.

1. **Configure the server.**
   ```sh
   cp .env.example .env
   ```
   Set `PUBLIC_URL` to the address the phone reaches, e.g. `https://apk.lan.stavros.fi` (production, [DEPLOYMENT.md](DEPLOYMENT.md)) or `http://192.168.1.10:8080` on a LAN. Also set `GITHUB_TOKEN`; see [SECRETS.md](SECRETS.md). Leave `REPO_USER`/`REPO_PASS` empty (no auth, see [DECISIONS.md](DECISIONS.md)).
2. **Add apps** to `catalog/apps.yaml` ([ADDING_APPS.md](ADDING_APPS.md)), then check it:
   ```sh
   ./dev validate
   ```
3. **Start the server.**
   ```sh
   ./dev up
   ./dev logs
   ```
   The first start generates the repo key and logs `generated NEW repo signing key … fingerprint=…`. You can print the fingerprint any time with:
   ```sh
   docker compose exec catalog /stavstore fingerprint
   ```
   The status page is `PUBLIC_URL/status`.
4. **Create the app config** `app/stavstore.properties` (gitignored):
   ```properties
   repo.url=http://192.168.1.10:8080/fdroid/repo
   repo.fingerprint=<fingerprint from step 3>
   ```
   Optional `repo.user`/`repo.pass` are only needed if you turn on `REPO_USER`/`REPO_PASS`.
5. **Create the app signing key** (once; back it up):
   ```sh
   scripts/gen-keystore.sh
   ```
   It writes `secrets/stavstore-release.jks` and `secrets/keystore.env`. Done 2026-12-05 in the main checkout; the same keystore is stored as GitHub Actions secrets for CI ([CI/CD](#cicd)).
6. **Build and publish the app.** Either:
   - **CI (default):** set the Actions variables `STAV_REPO_URL` and `STAV_REPO_FINGERPRINT` (the values of step 4), then tag a release ([CI/CD](#cicd)). Download the APK and publish it through the catalog:
     ```sh
     gh release download v0.7.8-stav.1 -R sfilargi/StavStore -p '*.apk' -D out/
     ./dev release-app out/StavStore-0.7.8-stav.1.apk
     ```
   - **Locally:** `./dev release-app` builds the signed release in the Android container from `app/stavstore.properties` and `secrets/`.

   Either way the APK is copied into the catalog's `/data/local/` and a poll is triggered. `app.stavstore` (`source: local`) then appears in the repo, and `/download/stavstore.apk` serves it.
7. **Install on the phone (GrapheneOS):**
   1. In the browser, open `PUBLIC_URL` (production: `https://apk.lan.stavros.fi`, LAN/VPN only) and tap **Download StavStore** (`PUBLIC_URL/stavstore.apk`).
   2. Allow the browser to install unknown apps when Android asks, and install the APK.
   3. Open StavStore. The StavStore repo is pre-configured with its fingerprint. Pull down to sync.
   4. Under Settings → Installer, keep **Session installer**.
   5. Allow StavStore to install unknown apps (Android asks on its first install). Silent updates need this; the e2e test grants it with `appops set … REQUEST_INSTALL_PACKAGES allow`.
   6. **Push (instant updates):** install **ntfy** from StavStore. In ntfy: Settings › Default server = `https://ntfy.lan.stavros.fi`; Settings › Manage users › add the ntfy.lan.stavros.fi user (the server requires login to subscribe, `require_login` checked 2026-12-05). Then open StavStore once: it registers with ntfy (UnifiedPush) and sends the endpoint to the catalog server. From then on a published update reaches the phone within seconds instead of at the next 12-hourly sync. Check: `ssh apps1.lan docker exec stavstore /stavstore push list`. If several UnifiedPush distributors are installed and none is the default, StavStore shows Android's chooser once. Without a distributor nothing changes (periodic sync only). Push-triggered syncs follow StavStore's auto-sync setting (network / charging; "never" ignores pushes).
8. **Move apps over from Obtainium.**
   - Apps with the same signer show up as installed or updatable.
   - The first update of an app that Obtainium installed asks for confirmation once, because Obtainium is still its installer of record. After that, StavStore owns updates and they are silent.
   - After that, uninstall Obtainium or stop it tracking those apps.

## Day to day

| Task | Command |
|---|---|
| Add or change apps | Edit `catalog/apps.yaml`, then `./dev validate` and `./dev reload` (SIGHUP: reload + poll) |
| Poll now | `./dev poll` |
| See state | `PUBLIC_URL/status`, `./dev logs` |
| Re-evaluate a rejected APK | `./dev cli retry <app-id>` then `./dev poll` |
| Push endpoints | `./dev cli push list` (registered phones), `push send` (push "sync" now), `push remove <url>`, `push clear` |

## Signer changed (`SIGNER CHANGED` on /status)

The new APK sits in `/data/quarantine/<id>-<sha>.apk`, with the reason next to it, and was **not** published.

1. Confirm the change is legitimate, e.g. an upstream announcement of a new signing key.
2. Set the new value as `signer:` for the app in `catalog/apps.yaml`. The value is on `/status` and in the log line.
3. Apply it:
   ```sh
   ./dev reload
   ./dev cli retry <app-id>
   ./dev poll
   ```
4. Android refuses to update an app across signing keys. On the phone, uninstall the app and install it again from StavStore.

## Upgrading

- **Server:**
  ```sh
  git pull
  ./dev up
  ```
  This rebuilds the image. `/data` is kept.
- **StavStore app:**
  1. Bump `stavRevision` in `app/app/build.gradle.kts` and merge to `main`.
  2. Tag `v<versionName>` and push the tag; the Release workflow publishes the signed APK ([CI/CD](#cicd)). Or run `./dev release-app` locally.
  3. Publish it through the catalog: `gh release download <tag> -p '*.apk' -D out/` then `./dev release-app out/<apk>`.
  4. Phones update StavStore through StavStore.
- **Upstream Droid-ify:**
  ```sh
  git subtree pull --prefix app https://github.com/Droid-ify/client <tag> --squash
  ```
  - Expect conflicts around `versionName`/`versionCode` in `app/app/build.gradle.kts`. Keep the StavStore form (`"<upstream>-stav.$stavRevision"`, `<upstreamCode> * 100 + stavRevision`) with the new upstream numbers, and reset `stavRevision` to 1.
  - Re-check that `defaultRepositories` in `model/Repository.kt` still routes to `StavStoreConfig`.
  - Then build and test (below).

## CI/CD

GitHub Actions, in `.github/`:

| Workflow | Trigger | Does |
|---|---|---|
| `ci.yml` (CI) | push to `main`, pull requests, manual | `./dev vet`, `./dev test`, `./dev validate`, server image build; app: StavStore unit tests and an unsigned release build (R8). |
| `release.yml` (Release app) | tag `v*`, manual | Builds the release APK signed with the StavStore keystore, verifies it (`scripts/ci-check-apk.sh`: package `app.stavstore`, v2 signature, tag = `v<versionName>`), uploads it as a workflow artifact. On a tag it also creates the GitHub Release with the APK, its `.sha256`, and the signing certificate SHA-256 in the notes. |

Both run the same Docker images as local development. `.github/actions/android-image` builds `docker/android-build.Dockerfile` with the buildx GitHub Actions layer cache, and restores the Gradle cache into `.ci-cache/gradle` (`GRADLE_CACHE`, mounted by `compose.yaml` instead of the `gradle-cache` volume).

Repo settings it needs (Settings → Secrets and variables → Actions):
- Secrets `STAV_KEYSTORE_B64` (base64 of `secrets/stavstore-release.jks`) and `STAV_KEYSTORE_PASSWORD` (from `secrets/keystore.env`). Set 2026-12-05.
- Variables `STAV_REPO_URL` and `STAV_REPO_FINGERPRINT`. Required for tag releases; manual runs without them build an APK with no repo preconfigured. Set: `STAV_REPO_URL` = `https://apk.lan.stavros.fi/fdroid/repo` (since 2026-12-20, app `0.7.8-stav.3`; before: `https://apk.stavros.fi/fdroid/repo`), `STAV_REPO_FINGERPRINT` = the repo fingerprint in [DEPLOYMENT.md](DEPLOYMENT.md).

Set them with:
```sh
base64 -w0 secrets/stavstore-release.jks | gh secret set STAV_KEYSTORE_B64 -R sfilargi/StavStore
(. secrets/keystore.env; printf %s "$STAV_KEYSTORE_PASSWORD") | gh secret set STAV_KEYSTORE_PASSWORD -R sfilargi/StavStore
gh variable set STAV_REPO_URL -R sfilargi/StavStore -b 'http://<host>:8080/fdroid/repo'
gh variable set STAV_REPO_FINGERPRINT -R sfilargi/StavStore -b '<./dev cli fingerprint>'
```

Release:
```sh
git tag v0.7.8-stav.1 && git push origin v0.7.8-stav.1
```
The tag must equal `v` + `versionName` (`0.7.8-stav.<stavRevision>`), otherwise the workflow fails.

## Building and testing

| What | Command |
|---|---|
| Server unit and integration tests | `./dev test` |
| Live upstream smoke test (throwaway volume) | `./dev smoke` |
| App debug build | `./dev build-app :app:assembleDebug` |
| App unit tests | `./dev build-app :app:testDebugUnitTest` |
| App test against a server-made index | `./dev build-app :app:testDebugUnitTest --tests 'com.looker.droidify.stavstore.*'` |
| Emulator end-to-end test | `./dev e2e` |

- `./dev smoke` needs network access. Set `GITHUB_TOKEN` in your shell to use a token.
- APKs from the app builds land in `app/app/build/outputs/apk/`.
- `StavStoreIndexTest` reads the index files in `app/app/src/test/resources/stavstore/`. They are generated by the server's pipeline from the fixture APKs, and checked with Droid-ify's own JAR verification, fingerprint code and parsers. Regenerate them with `./dev client-fixture` whenever the index format changes.
- `./dev e2e` needs `/dev/kvm`; the Docker daemon passes it in, so the host user doesn't need the `kvm` group. It:
  1. starts a throwaway catalog without auth (the deployed configuration) and an **empty** catalog, plus a local ntfy server (`binwiederhier/ntfy:v2.38.3`) in the catalog container's network namespace, which also gets the address `10.0.2.2` so the endpoint URL the phone gets works from the server too (`PUSH_HOSTS=http://10.0.2.2:18090`);
  2. builds the debug app with `STAV_PROPERTIES=out/e2e/stavstore.properties`, pointing at `10.0.2.2`;
  3. boots `docker/android-emulator.Dockerfile` (`aosp_atd` API 36), waits until the host is reachable, installs the ntfy app (1.25.2 F-Droid flavor, sha256 pinned in the script) and sets its default server to the e2e ntfy (`adb root`, its `MainPreferences.xml`), installs StavStore, grants it "install unknown apps", and installs `server/testdata/rotation_37.apk` (versionCode 37) with StavStore as installer of record;
  4. launches StavStore and waits for its push registration (`StavPush: register: HTTP 204`), then signals the host (`out/e2e/push-ready`), which swaps in `scripts/e2e-catalog.yaml` (one IzzyOnDroid app) and sends SIGHUP: the poll publishes the app, the index changes and the server pushes. No sync is forced;
  5. checks the push (`RESULT push`: endpoint registered, server log `push sent endpoints=1 ok=1`);
  6. checks that the app's database contains the synced catalog app (`RESULT sync`);
  7. checks that RotationControl was silently auto-updated 37 → 63 from the catalog, with no user action (`RESULT update`): the push-triggered sync did it.

  Observed 2026-12-05 with push (0.7.8-stav.2): register, push (`push sent endpoints=1 ok=1`), sync and the silent update 37 → 63 all passed with no forced sync.

  Earlier (forced sync job, before push): sync passed in every run after the network wait was added. The silent update passed in 4 of 5 runs once the appop was granted; in the failing run Android opened its install confirmation (`CONFIRM_INSTALL`) at session commit, cause not determined.

  Its artifacts (logcat, screenshot, UI dump, databases, `after-update.txt`) go to `out/e2e/`.

The Android container image is `docker/android-build.Dockerfile` (JDK 21, cmdline-tools 24.0, `platforms;android-37.1`, `build-tools;37.0.0` and `36.0.0`). The Gradle cache is the `stavstore_gradle-cache` volume. Droid-ify's `gradle-daemon-jvm.properties` asks for a JetBrains JDK 21, which Gradle provisions into that cache on the first build.

## Backup and restore

Back up these:
- the `/data` volume, especially `keys/`;
- `secrets/`;
- `app/stavstore.properties`;
- `.env`.

```sh
# backup
docker run --rm -v stavstore_stavstore-data:/data:ro -v "$PWD":/b alpine \
  tar czf /b/stavstore-data-$(date +%F).tgz -C /data keys state.db repo local
# restore (server stopped)
docker run --rm -v stavstore_stavstore-data:/data -v "$PWD":/b alpine \
  sh -c 'tar xzf /b/stavstore-data-YYYY-MM-DD.tgz -C /data && chown -R 65532:65532 /data'
```

`cache/`, `tmp/` and `quarantine/` don't need backing up.

## Key rotation

- **Repo key** (`/data/keys/repo.*`):
  1. Stop the server.
  2. Move `keys/` away.
  3. Start the server; it generates a new key with a new fingerprint.
  4. Update `repo.fingerprint` in `app/stavstore.properties`, bump `stavRevision`, and run `./dev release-app`.
  5. Phones still pin the old fingerprint. Either edit the repo's fingerprint in StavStore (Repositories → StavStore → Edit), or reinstall StavStore.
- **App signing key** (`secrets/stavstore-release.jks`): can't be rotated in place. Android rejects updates signed with a different key, so every phone must uninstall and reinstall StavStore. Keep it backed up offline.
