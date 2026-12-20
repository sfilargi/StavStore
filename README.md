# StavStore

Self-hosted, curated app store for GrapheneOS (or any Android device).

- **Catalog server** (`server/`, Go, Docker): polls GitHub, GitLab, Forgejo/Codeberg, F-Droid/IzzyOnDroid and plain web pages for the apps listed in `catalog/apps.yaml`. It downloads each APK, verifies its signature and pins the signer, then publishes a signed F-Droid repository.
- **StavStore app** (`app/`, Droid-ify fork): has the StavStore repo built in. It installs and silently updates apps from your server.

The phone only talks to your server. The server polls upstream with one token and uses conditional requests (`ETag`), so you don't hit the per-device throttling Obtainium has.

## Quickstart

Everything runs in Docker; the only host requirements are Docker and Compose.

```sh
cp .env.example .env              # set PUBLIC_URL, GITHUB_TOKEN
$EDITOR catalog/apps.yaml         # add apps (docs/ADDING_APPS.md)
./dev up                          # build + start the catalog on :8080
./dev logs                        # first start prints the repo fingerprint
```

Then build and install the app. The steps are in [docs/OPERATIONS.md](docs/OPERATIONS.md#first-time-setup).

## Commands

`./dev help` lists everything. The common ones:

| Command | What it does |
|---|---|
| `./dev test` | Go unit and integration tests (in container) |
| `./dev smoke` | Live test against real upstreams in a throwaway volume |
| `./dev up` / `down` / `logs` | Run the catalog server |
| `./dev reload` | Re-read `catalog/apps.yaml` and poll |
| `./dev poll` | Poll now |
| `./dev validate` | Validate `catalog/apps.yaml` |
| `./dev build-app [task]` | Gradle task in the Android container (default `:app:assembleRelease`) |
| `./dev release-app [apk]` | Build the signed app (or take a CI-built APK) and publish it through the catalog |

## Docs

- [Architecture](docs/ARCHITECTURE.md)
- [Operations](docs/OPERATIONS.md): setup, deploy, upgrade, backup, key rotation, upstream merges
- [Deployment](docs/DEPLOYMENT.md): the production instance at https://apk.lan.stavros.fi (apps1, LAN/VPN only)
- [Adding apps](docs/ADDING_APPS.md)
- [Decisions](docs/DECISIONS.md)
- [Secrets](docs/SECRETS.md): where every secret lives
- [Sibling projects](docs/SIBLINGS.md): stavmail and network, where they stand
- [Molly](docs/MOLLY.md): how Molly (Signal fork) gets pushes over UnifiedPush/ntfy

## License

GPL-3.0. `app/` is a fork of [Droid-ify](https://github.com/Droid-ify/client) (GPL-3.0).
