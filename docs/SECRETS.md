# Secrets

This file lists locations only. Never commit secret values. Everything below is gitignored or lives in a Docker volume.

| Secret | Location | Created by | Used by | Notes |
|---|---|---|---|---|
| Server env: `GITHUB_TOKEN`, `HOST_TOKENS` (and `REPO_USER`/`REPO_PASS`, unset by default) | Production: apps1 `/tank/apps/apps1/stavstore/.env` (0600, not created yet). Local: `.env` (repo root, next to `compose.yaml`) | You, from `.env.example` | `catalog` service | `GITHUB_TOKEN`: fine-grained token, public repositories read-only, no extra permissions. `HOST_TOKENS`: `host=token,…` for GitLab/Forgejo hosts. |
| Repo index signing key | Production: apps1 `/tank/apps/apps1/stavstore/data/keys/repo.key` (+ `repo.crt`), 0600, on nas1 `tank`. Copy in OpenBao `secret/stavstore/repo-signing` (fields `repo_key`, `repo_crt`, `fingerprint`, `note`; stored 2026-12-06, SHA-256 of both fields compared with the files on apps1). Local dev: Docker volume `stavstore_stavstore-data`: `/data/keys/repo.key` | Server, on first start | Index signing | Its SHA-256 fingerprint is pinned in the app build. Losing it means rebuilding the app (docs/OPERATIONS.md#key-rotation). Back up. |
| App release keystore | `secrets/stavstore-release.jks` (main checkout), and GitHub Actions secret `STAV_KEYSTORE_B64` (base64) | `scripts/gen-keystore.sh` (2026-12-05) | `./dev release-app`, `release.yml` | Certificate SHA-256 `3dd4c6f9968c4ffdd9591849acc9f1ff6fbbc11bee62e7ce571ea5302ce53544` (pinned as `signer` of `app.stavstore` in `catalog/apps.yaml`). Signs every StavStore install. Losing it forces an uninstall/reinstall on every phone. Back up offline. |
| Keystore password | `secrets/keystore.env` (`STAV_KEYSTORE_PASSWORD`, `STAV_KEY_ALIAS`), and GitHub Actions secret `STAV_KEYSTORE_PASSWORD` | `scripts/gen-keystore.sh` | `scripts/release-app.sh`, `release.yml` (passed to Gradle as env) | Alias is `stavstore`. |
| App repo config: URL, fingerprint (and optional basic-auth user/pass) | `app/stavstore.properties` | You (docs/OPERATIONS.md step 4) | Gradle → `BuildConfig.STAV_REPO_*` | The credentials are compiled into the APK. Anyone holding the APK can read them, so only share it with your own devices. |

The emulator test (`./dev e2e`) runs without auth; it writes `out/e2e/stavstore.properties` (gitignored).
The smoke test (`./dev smoke`) exercises the optional auth with throwaway credentials (`smoke`/`smoke-pass`) and a throwaway volume. If `GITHUB_TOKEN` is set in your shell, it is passed through to the container.

GitHub Actions **variables** (not secrets) `STAV_REPO_URL` and `STAV_REPO_FINGERPRINT` hold the values compiled into CI-built APKs. CI writes the keystore to `secrets/` on the runner only for the build and deletes it afterwards. Secrets are not exposed to workflows run from forks.

The GitHub repo is public (2026-12-05). Before it was made public, the full history was scanned (gitleaks on all StavStore-authored files, plus pattern greps over every commit); the only hits were the throwaway smoke-test credentials.

## OpenBao

`https://bao.lan.stavros.fi:8200` (LAN only), KV v2 at `secret/`; root token in `~/.bao-token` (0600) on dev1. Setup: the network repo's `HANDOVER.md`.

Restore the repo signing key on apps1 (then `docker restart stavstore`; check `/stavstore fingerprint` = `2F9C44A8…7225B4`):

```sh
umask 077
curl -s -H "X-Vault-Token: $(cat ~/.bao-token)" https://bao.lan.stavros.fi:8200/v1/secret/data/stavstore/repo-signing \
  | python3 -c 'import json,sys; d=json.load(sys.stdin)["data"]["data"]
open("repo.key","w").write(d["repo_key"]); open("repo.crt","w").write(d["repo_crt"])'
# copy both into /tank/apps/apps1/stavstore/data/keys/ (repo.key 0600)
```
