# Sibling projects

Snapshot of the neighbouring repositories as of 2026-12-06. Paths are relative to this repository's parent directory
(`~/projects`). Check each repository for the current state.

## stavmail (`../stavmail`)

Self-hosted mail: Rust `stavmail-core` (LMTP + HTTP API on PostgreSQL), Next.js web UI, iOS and Android apps.

- Production: `mail.stavmail.com` (MX/SMTP), web at `https://stavmail.com`. Inbound Postfix :25 → core LMTP
  `127.0.0.1:2624`; browser → Caddy :443 → `stavmail-web` :3000 → core HTTP :2630.
- Deployed with Ansible from a local container (`infra/ansible/README.md`). DNS in Route 53 (`stavmail.com`,
  `stav.cc`, `stavros.fi`).
- Push: APNs (iOS), UnifiedPush (Android `foss`), FCM (Android `play`). Android signing key and FCM service account in
  OpenBao (`docs/secrets-openbao.md`).
- Latest (2026-12-06): Android 1.1 (versionCode 2); `play` has its own application id; both builds published to
  StavStore; Android APKs built by CI on a self-hosted runner on dev1.
- Earlier: iOS HIG-native rebuild (v3.13–v3.16), Inbox action order (Archive · Block · Report spam), reader shows
  which own address mail was sent to.
- On origin, not yet pulled locally at snapshot time: rspamd spam learning on Valkey (Report spam / Not spam train
  per-account Bayes); TODO about mac1 running CI and the build service at once.
- Open: `TODO.md` (2026-11-20 review findings; security audit 2026-11-27 items #11, #21, #8/#16).
- Other worktree: `/scratch/stavmail-offline` (`offline-sync`, with `-web`/`-ios`/`-android` branches).
- Docs index: `docs/README.md`. Changelog entry required per change (`changelog/`).

## network (`../network`)

Home network and infrastructure. Read `HANDOVER.md`, then `TODO.md`, then `Migration Plan.md` (status at the top,
change record in §17).

- Migration complete. Hosts:
  - `nas1` — ZFS `/tank` (NFS to apps1/media1).
  - `apps1` — apps, Samba, OpenBao (`https://bao.lan.stavros.fi:8200`), ntfy, keysd, **StavStore** (`:8060`).
  - `media1` — media stack.
  - `rpi1` — Uptime Kuma, Beszel, status wall, only mail sender (Postfix → SES).
  - `gateway` — Caddy (public only keys + autowg since 2026-12-20; `apk`/`ntfy` are now `*.lan.stavros.fi` on apps1's Caddy), autowg, acme-dns-proxy.
  - `gpu1` — Matrix (+ existing Ollama/Open WebUI).
  - `dev1` — off-limits except the devsite (`https://dev1.lan.stavros.fi:8443`).
- Rules: ask before every change on an existing host; record each change as a §17 row with validation and rollback;
  PQC wherever supported (`AGENTS.md`).
- Recent (2026-12-05):
  - keys 0.4.0 — PQC SSH user certificates after a FIDO2 assertion (`keys/`); temporary non-PQC P-384 exception for
    the Mac.
  - autowg 0.4.0 — security keys replace the password.
  - ntfy 2.38.3 on apps1 (`phase19/ntfy/`) — the UnifiedPush server StavStore uses.
  - StavStore rows in §17: DNS, apps1 stack, gateway Caddy site, StavMail 1.0/1.1, Bitwarden, ntfy, LocalSend, push
    (0.7.8-stav.2), healthcheck fix.
- Open (`TODO.md`): keys rollout (hosts trust the CA, retire the P-384 CA); UPS real shutdown/wake tests and BIOS;
  off-site backup via nasback to S3 Deep Archive (running; offline copy of the master key still open); Synology
  erase; Vaultwarden 2FA; printer scan destination; kvm2; gateway reboot; destructive cleanup items.
- Git: `master` was 6 commits ahead of origin at snapshot time. Other worktrees: `gateway-trixie`, `keys`,
  `nasback-offsite`.
- `network-map.md` and `backups/` contain secrets; the GitHub repo is private.
