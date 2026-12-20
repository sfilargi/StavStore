# Decisions

## 2026-12-05: Server polls upstream; the phone talks only to the server

**Problem:** Obtainium is a phone-only client. Every search and update check goes from the device straight to GitHub and the other sources. Unauthenticated GitHub allows 60 core requests/hour and 10 search requests/minute (checked live 2026-12-05), so Obtainium gets throttled.

**Decision:** a self-hosted catalog server does all upstream polling:
- with one token;
- with conditional requests (unchanged responses are `304` and don't count against GitHub's limit);
- with at most 2 requests in flight per host;
- backing off until the host's reset time after a 403/429.

## 2026-12-05: Publish a standard signed F-Droid repo

**Decision:** the server emits `index-v1.jar` (what Droid-ify 0.7.8 syncs, `RepositoryUpdater.kt`) plus `entry.jar`/`index-v2.json`.

**Why:** the protocol is standard, so the client fork stays a thin rebrand, and any F-Droid client can be used as a fallback. Signing is done in Go: JAR v1, SHA-256 digests, SHA256withRSA PKCS#7 without signed attributes. It is verified by the JDK's `jarsigner` in tests and in the smoke script.

## 2026-12-05: Fork Droid-ify for the client

**Candidates** (checked 2026-12-05):

| Client | License | Notes |
|---|---|---|
| **Droid-ify** | GPL-3.0 | Kotlin, 7.8k stars, active, v0.7.8 |
| Neo Store | GPL-3.0 | Kotlin, less active |
| F-Droid client | GPL-3.0 | Upstream is on GitLab; heavier |
| Accrescent | Apache-2.0 | Own repo format, not F-Droid |
| Aurora Store | GPL-3.0 | Play Store client; not applicable |

**Why Droid-ify:**
- It already pins repo fingerprints.
- It supports per-repo basic auth.
- It validates APK hash, signer and permissions.
- It installs through a PackageInstaller session with `USER_ACTION_NOT_REQUIRED`, which gives silent updates on GrapheneOS.

**How it's vendored:** as a squashed git subtree at `app/`. Upstream updates are a `git subtree pull`, and the StavStore diff is kept to a few files ([ARCHITECTURE.md](ARCHITECTURE.md#client-app)).

## 2026-12-05: Signer pinning — explicit pin, else trust on first use

**Rule:** each app's APK signer must match `signer:` in the catalog. If that is empty, it must match the signer recorded on the first successful fetch. A mismatch is quarantined, reported on `/status`, and never published.

**Why:** this catches compromised release channels without forcing every signer to be looked up by hand.

**Upstream F-Droid repos** are pinned the same way. Built-in pins for f-droid.org (`43238D51…`) and IzzyOnDroid (`3BF0D6AB…`) were verified live 2026-12-05.

## 2026-12-05: LAN/VPN only, no auth

**Decision:** the server is meant to sit behind LAN, Tailscale or WireGuard. The repo, status page and APK download are public; `REPO_USER`/`REPO_PASS` are left unset. The store is managed through the CLI and `catalog/apps.yaml`, so there's nothing on the web side to log in to.

**Why no auth is safe:** integrity never depended on it. The app accepts only an index signed by the repo key pinned in its build, every APK must match the SHA-256 and signer in that index, and the server refuses APKs whose signer changed. Auth would only hide which apps are in the catalog, and on LAN/VPN the only clients are your own devices.

**Still supported:** setting `REPO_USER`/`REPO_PASS` (and `repo.user`/`repo.pass` in the app build) turns on basic auth for everything except icons, which Droid-ify's image loader fetches without credentials. Security-key (WebAuthn) login was considered and dropped: it needs HTTPS and a touch per login, so it can't serve background sync.

**Cleartext:** upstream Droid-ify forbids cleartext HTTP in release builds. StavStore sets `cleartext_allowed=true` (`app/app/src/main/res/values/strings.xml`) so the app can reach a plain-HTTP LAN/VPN server. Integrity doesn't depend on TLS: the index is signed and pinned, and every APK is checked against the index's SHA-256 and signer.

**Implication:** over plain HTTP, anyone on the path can see which apps are downloaded, but can't substitute them. Use a VPN, or put the server behind a TLS proxy, if you go beyond a trusted LAN.

## 2026-12-05: Catalog as code, no write UI

**Decision:** apps are added by editing `catalog/apps.yaml` (versioned), then `./dev reload`. The status page is read-only.

**Why:** a smaller attack surface, and every change is in git.

## 2026-12-05: Go + pure-Go SQLite, distroless image

**Decision:** the server is a single static binary (`CGO_ENABLED=0`, `modernc.org/sqlite`) on `gcr.io/distroless/static-debian12:nonroot`. It has no shell and runs as uid 65532. The healthcheck is the binary's own `healthcheck` subcommand.

## 2026-12-05: App defaults

**Defaults:**
- auto-update on;
- auto-sync on any network;
- third-party download stats off (`dlStatsEnabled`);
- third-party reproducible-build logs off (`rbLogsEnabled`).

**Why:** the repo is curated and private, and the client should not contact third parties by default.

## 2026-12-05: Public GitHub repo, app signed in CI

**Decision:** the source is public at `github.com/sfilargi/StavStore`. GitHub Actions tests every push and, on a `v*` tag, builds the StavStore APK, signs it with the release keystore (stored as Actions secrets) and attaches it to a GitHub Release.

**Why:** releases are reproducible from a tag rather than from one machine. Nothing in the repo is secret: the repo signing key lives in the server's `/data` volume, the app keystore in gitignored `secrets/` and in Actions secrets, and the store has no auth.

**Implication:** anyone with write access to the GitHub repo can produce a StavStore APK signed with the real key. Keep the keystore backed up offline too; losing it forces a reinstall on every phone.

## 2026-12-05: Production on apps1, public at apk.stavros.fi

**Decision (owner):** the catalog runs as a Docker stack on `apps1`, published at `https://apk.stavros.fi` and `https://apk.stav.cc` through the gateway Caddy, like the other public home services. This supersedes "LAN/VPN only" above for production; "no auth" stays.

**Why:** phones get updates anywhere without the VPN, and the gateway already terminates TLS (Let's Encrypt, PQC hybrid `X25519MLKEM768`).

**Implication:** the catalog list, `/status` and every published APK are readable from the internet. Integrity is unchanged (signed index pinned in the app, per-APK hash and signer checks). The server port 8060 on apps1 accepts only the LAN (nftables), so the internet reaches it only through Caddy.

**Root page:** `/` is a download page for the StavStore app and `/stavstore.apk` is the direct link (owner request), so a new phone needs only the hostname.


## 2026-12-05: Push-triggered sync over UnifiedPush, default ntfy.stav.cc

**Request (owner):** enable UnifiedPush in the store, default `https://ntfy.stav.cc`; chosen variant: push-triggered updates.

**Decision:** the app registers with the phone's UnifiedPush distributor (ntfy, installed from StavStore) and sends the endpoint to the catalog server; the server pushes after every index change, and the app runs its normal sync + auto-update job ([ARCHITECTURE.md](ARCHITECTURE.md#push)). The periodic 12-hour sync stays as the fallback.

**Why this shape:**
- UnifiedPush keeps Google out (GrapheneOS without Play services) and reuses the ntfy server already running for StavMail.
- The push carries no data, so it needs no encryption and can't inject anything: the sync still checks the signed, pinned index.
- Registration stays unauthenticated (no auth anywhere, see "LAN/VPN only, no auth"). The server only POSTs to allowed origins (`PUSH_HOSTS`, default `ntfy.stav.cc`), follows no redirects, and keeps at most 100 endpoints, so the endpoint can't be used to make it call arbitrary URLs. Someone could fill the 100 slots with junk ntfy topics, which would block new phones from registering (existing ones keep working); `stavstore push clear` resets it.
- "Default ntfy.stav.cc" lives in two places: the server's `PUSH_HOSTS` default and the ntfy app's Default server setting on the phone (the distributor, not StavStore, picks the push server; an upstream APK can't be preset).

## 2026-12-20: Back to LAN/VPN only, at apk.lan.stavros.fi

**Decision (owner):** no home service on the internet except key signing and the VPN enrollment page ("move all services to vpn"; "it can resolve internally in the .lan"; apk/OTA moves too). The catalog is now `https://apk.lan.stavros.fi`, served by apps1's own Caddy (network repo `phase21/lan-only`). This supersedes "Production on apps1, public at apk.stavros.fi"; "no auth" stays. Push default: `ntfy.lan.stavros.fi`.

**Implication:** phones need the home LAN or the autowg VPN to sync. Apps built with the old `STAV_REPO_URL` (`https://apk.stavros.fi/fdroid/repo`) can't reach the repo; a new build with `https://apk.lan.stavros.fi/fdroid/repo` must be installed by hand once. UnifiedPush endpoints on `ntfy.stav.cc` stop working; phones re-register through ntfy at `https://ntfy.lan.stavros.fi`.
