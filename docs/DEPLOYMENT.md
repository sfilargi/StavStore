# Production deployment (apps1, since 2026-12-05)

StavStore's catalog server runs on the home network's `apps1` (192.168.1.15), behind the gateway Caddy. Host-side
records (change log, network map) are in the `sfilargi/network` repo (`Migration Plan.md` §17, `network-map.md`).

| Item | Value |
|---|---|
| Public URLs | `https://apk.stavros.fi` (`PUBLIC_URL`), `https://apk.stav.cc` (same site). No auth ([DECISIONS.md](DECISIONS.md)) |
| Root page | `/` = StavStore download page; `/stavstore.apk` = latest StavStore APK (also `/download/stavstore.apk`); `/status` = catalog status |
| Repo address | `https://apk.stavros.fi/fdroid/repo` |
| Repo fingerprint | `2F9C44A8723FFC0AF49FADC2CD111746BDB9571A0FDE05DB0720D92AF47225B4` (key generated on apps1 2026-12-05 18:41 PST) |
| DNS | Route 53 CNAMEs `apk.stavros.fi` → `home.stavros.fi`, `apk.stav.cc` → `home.stav.cc` (TTL 300, profile `dns-management`) |
| TLS | Gateway Caddy (Let's Encrypt, HTTP-01; TLS 1.3 with `X25519MLKEM768` verified 2026-12-05). Site block appended to `/etc/caddy/Caddyfile` (backup `Caddyfile.bak-20261205-184134-stavstore`), source [`deploy/apps1/Caddyfile.snippet`](../deploy/apps1/Caddyfile.snippet) |
| Service | apps1 Docker stack `/tank/apps/apps1/stavstore/` (NFS from nas1): `docker-compose.yml` ([source](../deploy/apps1/docker-compose.yml)), `catalog/apps.yaml`, `data/` (= `/data`), `.no-auto-update` (local image; skipped by apps1's daily `docker-auto-update`) |
| Container | `stavstore`, image `localhost/stavstore:current` (previous kept as `:previous`), host network, listens `192.168.1.15:8060` plain HTTP, read-only rootfs, all caps dropped, `no-new-privileges` |
| Firewall | `apps1-stavstore-fw.service` → `/etc/nftables.d/apps1-stavstore-fw.nft`, table `inet apps1_stavstore`: :8060 only from `192.168.0.0/21`, IPv6 dropped ([source](../deploy/apps1/)) |
| GitHub | Actions variables `STAV_REPO_URL`, `STAV_REPO_FINGERPRINT` set to the values above (2026-12-05) |
| Push | `PUSH_HOSTS: ntfy.stav.cc` (compose): phones register `https://ntfy.stav.cc/up…` UnifiedPush endpoints at `POST /push/register` (public, like the repo); after a poll that changed the index the server POSTs `sync` to each (log `push sent`). apps1 → `https://ntfy.stav.cc` verified 2026-12-05; ntfy.stav.cc accepts anonymous publishes to `up*` topics (tested 2026-12-05). Phone setup: [OPERATIONS.md](OPERATIONS.md) step 7.6 |
| Logs | `ssh apps1.lan docker logs stavstore` |
| Healthcheck | `/stavstore healthcheck` → `GET /healthz` on the `LISTEN` host (`192.168.1.15:8060`; loopback only when `LISTEN` binds all addresses). Until 2026-12-05 19:1x PST it always used `127.0.0.1`, which apps1 refuses (listen is 192.168.1.15 only) → container `unhealthy`, Kuma "apps1: containers healthy" DOWN. Fixed in image `4efab63e-dirty` (branch `fix/healthcheck-host`, deployed with `deploy.sh`; `:previous` = the unfixed image). The 2026-12-05 19:38 deploy of `e163b446` (branch `feat/unifiedpush`, cut before the fix) brought the bug back: unhealthy again, and apps1's nightly `docker-auto-update` skipped on 2026-12-06. Redeployed from `main` `ee78a228` on 2026-12-06 10:31 PST. **Deploy only from `main` or from a branch that contains `98e39790`** |

## Procedures (run from a checkout on dev1)

| Task | Command |
|---|---|
| Deploy server code + catalog | `deploy/apps1/deploy.sh` (builds with `./dev build-server`, ships via `docker save \| ssh apps1 docker load`, recreates the container) |
| Catalog change only | `deploy/apps1/deploy.sh catalog` (copies `catalog/apps.yaml`, SIGHUP = reload + poll) |
| Publish a StavStore APK | `gh release download <tag> -R sfilargi/StavStore -p '*.apk' -D out/` then `deploy/apps1/publish-apk.sh out/StavStore-<ver>.apk` |
| Poll now | `ssh apps1.lan docker kill -s USR1 stavstore` |
| Fingerprint | `ssh apps1.lan docker exec stavstore /stavstore fingerprint` |
| Push endpoints | `ssh apps1.lan docker exec stavstore /stavstore push list` (or `send`, `remove <url>`, `clear`) |
| Roll back the image | `ssh apps1.lan 'cd /tank/apps/apps1/stavstore && docker tag localhost/stavstore:previous localhost/stavstore:current && docker compose up -d --force-recreate'` |

## Remove

1. apps1: `cd /tank/apps/apps1/stavstore && docker compose down`; `sudo systemctl disable --now apps1-stavstore-fw.service`; remove the unit and `/etc/nftables.d/apps1-stavstore-fw.nft`. Keep `data/keys/` unless the fingerprint is to be abandoned.
2. gateway: restore `/etc/caddy/Caddyfile.bak-20261205-184134-stavstore` (or delete the `apk.stav.cc, apk.stavros.fi` block), `caddy validate`, `systemctl reload caddy`.
3. Route 53: delete the two `apk` CNAMEs.

## Open

- **Back up the repo key** `data/keys/` (losing it means rebuilding the app with a new fingerprint and reinstalling): it is on nas1's `tank` with the rest of the stack; an off-site copy (e.g. OpenBao `secret/stavstore/repo-key`) is not set up.
- `GITHUB_TOKEN` not set yet (`/tank/apps/apps1/stavstore/.env`, 0600): unauthenticated GitHub allows 60 requests/hour.
