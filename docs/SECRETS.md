# Secrets

This file lists locations only. Never commit secret values. Everything below is gitignored or lives in a Docker volume.

| Secret | Location | Created by | Used by | Notes |
|---|---|---|---|---|
| Server env: `GITHUB_TOKEN`, `HOST_TOKENS` (and `REPO_USER`/`REPO_PASS`, unset by default) | `.env` (repo root, next to `compose.yaml`) | You, from `.env.example` | `catalog` service | `GITHUB_TOKEN`: fine-grained token, public repositories read-only, no extra permissions. `HOST_TOKENS`: `host=token,…` for GitLab/Forgejo hosts. |
| Repo index signing key | Docker volume `stavstore_stavstore-data`: `/data/keys/repo.key` (+ `repo.crt`) | Server, on first start | Index signing | Its SHA-256 fingerprint is pinned in the app build. Losing it means rebuilding the app (docs/OPERATIONS.md#key-rotation). Back up. |
| App release keystore | `secrets/stavstore-release.jks` | `scripts/gen-keystore.sh` | `./dev release-app` | Signs every StavStore install. Losing it forces an uninstall/reinstall on every phone. Back up offline. |
| Keystore password | `secrets/keystore.env` (`STAV_KEYSTORE_PASSWORD`, `STAV_KEY_ALIAS`) | `scripts/gen-keystore.sh` | `scripts/release-app.sh` (passed to Gradle as env) | |
| App repo config: URL, fingerprint (and optional basic-auth user/pass) | `app/stavstore.properties` | You (docs/OPERATIONS.md step 4) | Gradle → `BuildConfig.STAV_REPO_*` | The credentials are compiled into the APK. Anyone holding the APK can read them, so only share it with your own devices. |

The emulator test (`./dev e2e`) runs without auth; it writes `out/e2e/stavstore.properties` (gitignored).
The smoke test (`./dev smoke`) exercises the optional auth with throwaway credentials (`smoke`/`smoke-pass`) and a throwaway volume. If `GITHUB_TOKEN` is set in your shell, it is passed through to the container.
