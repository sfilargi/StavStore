# Molly and UnifiedPush (ntfy)

Research notes, 2026-12-06. Sources: the `mollyim/mollyim-android` and `mollyim/mollysocket` READMEs on GitHub. The
Molly wiki has no UnifiedPush page (its pages: Changelog, Data Encryption At Rest, Migrating From Signal).

Signal itself only does FCM or a persistent WebSocket. Molly adds UnifiedPush, but ntfy alone is not enough: it needs
**MollySocket**, a separate server.

## Flow

1. MollySocket logs in to Signal as a linked device **without an encryption key** and keeps a connection to the
   Signal server open.
2. When an event arrives, it sends an empty "notifications present" push to the UnifiedPush endpoint (an ntfy topic).
3. The ntfy server notifies the ntfy app on the phone (the distributor), which wakes Molly.
4. Molly fetches and decrypts the messages directly from Signal. Message content never passes through MollySocket or
   ntfy.

## Phone

- Molly: Settings → Notifications → delivery method **UnifiedPush** → scan the QR code on the MollySocket web page
  (does not scan in a dark theme). Account ID shows under Settings → Notifications → UnifiedPush; reconfigure via
  "MollySocket server".
- Distributor: ntfy app (`io.heckel.ntfy`), pointed at the ntfy server in use (ntfy.sh or self-hosted).
- Turn off battery restrictions for Molly and ntfy.
- One build only: Molly and Molly-FOSS were merged into a single free version. Push options: open-source FCM
  implementation, WebSocket, UnifiedPush.

## MollySocket

- Install: `ghcr.io/mollyim/mollysocket:latest`, `cargo install mollysocket`, or a release binary
  (https://github.com/mollyim/mollysocket/releases). State: one SQLite file.
- Modes:
  - **Web server** (default): listens on `127.0.0.1:8020`; needs an HTTPS reverse proxy (Molly connects over HTTPS
    only). Proxy must pass `Host` and `X-Original-URL`, otherwise Molly shows a URL-mismatch alert.
  - **Air-gapped**: `webserver = false`; paste the parameters from Molly's "Air Gapped" screen into
    `mollysocket <params>` (or `docker compose run mollysocket <params>`) once. No inbound access needed; Molly cannot
    test the setup.
- Config (file key / env var / default):

  | Key | Env var | Default |
  |---|---|---|
  | `host` | `MOLLY_HOST` | `127.0.0.1` |
  | `port` | `MOLLY_PORT` | `8020` |
  | `webserver` | `MOLLY_WEBSERVER` | `true` |
  | `allowed_endpoints` | `MOLLY_ALLOWED_ENDPOINTS` | `["*"]` |
  | `allowed_uuids` | `MOLLY_ALLOWED_UUIDS` | `["*"]` |
  | `db` | `MOLLY_DB` | `db.sqlite` |
  | `vapid_privkey` | `MOLLY_VAPID_PRIVKEY` | none |
  | `vapid_key_file` | `MOLLY_VAPID_KEY_FILE` | none (takes precedence over `vapid_privkey`) |

  Config file via `MOLLY_CONF` or `-c`; log level via `RUST_LOG` (default `error`). VAPID key: `mollysocket vapid gen`.
- A self-hosted or LAN ntfy server must be listed explicitly: `allowed_endpoints = ['https://ntfy.example']`.

## Trust

MollySocket holds linked-device credentials. It cannot read messages or contacts, but it can delete the account,
change the recovery key and take the account over (safety numbers change), and remove the registration lock. The
README says to trust it like the Signal server.

## Limitations

- UnifiedPush only when Molly is the primary device, not a linked device.
- The READMEs say nothing about calls or delivery latency.

## Distribution

- GitHub releases (https://github.com/mollyim/mollyim-android/releases/latest), F-Droid repo
  `https://molly.im/fdroid/`, Accrescent (`im.molly.app`).
- Signing certificate SHA-256: `6aa80fdf4a8cc13737cfb434fc0cde486f09cf8fcda21a67bea5ee1ca2700886`.
- In the StavStore catalog since 2026-12-06 (`im.molly.app`, GitHub releases, signer pinned). v8.37.3-2 (versionCode
  178602): package `im.molly.app`, minSdk 27, one APK with arm64-v8a, armeabi-v7a, x86_64; signer verified with
  `stavstore inspect`.
