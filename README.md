# MyCasa-AppManagement

This is the MyCasa fork of IceWhale's [CasaOS-AppManagement](https://github.com/IceWhaleTech/CasaOS-AppManagement). [MyCasa](https://github.com/craigmoyle/MyCasa) is a maintained fork of CasaOS, which is end-of-life upstream. It is not affiliated with or endorsed by IceWhale.

App management service manages the CasaOS app lifecycle: installing, running, updating and removing Docker compose apps, and loading app stores. It is the component that talks to Docker.

## Version

v1.3.10, based on upstream tag `v0.4.10-alpha2` (reports 0.4.5 upstream; this build reports 1.3.10). Release: [v1.3.10](https://github.com/craigmoyle/MyCasa-AppManagement/releases/tag/v1.3.10); asset `linux-amd64-casaos-app-management-v1.3.10.tar.gz` (with a `.sha256` file next to it). Earlier releases: v1.3.9 (a crash after the start is a failed update), v1.3.8 (a failed update brings the app back), v1.3.7 (keeps `$` and values), v1.3.6 (request-log redaction), v1.3.5 (check-then-update never downgrades), v1.3.4 (image update awareness), v1.3.3 (the dependency uplift on its own).

## What MyCasa changed

- **A crash after the start is a failure (v1.3.9).** New containers are watched for 60 s after an update or settings save; a crash loop or non-zero exit is reported with the log lines, and nothing is rolled back because the new version has already run.
- **A failed update no longer takes the app down (v1.3.8).** "Check then update" skips devices the host does not have, like install does, and if the new containers do not start the previous ones come back on the previous image.
- **Settings and install keep your values (v1.3.7).** `$` is no longer doubled on Save or eaten on install, and a failed pull or `up` is reported and the previous compose file and containers come back. **Needs MyCasa-UI v0.4.31** (same release set).
- **Request log (v1.3.6).** The request log no longer records the URL query, so the login token of the container terminal WebSocket (`?token=`) is not written to the journal; anything secret-looking left in a log line is redacted. Details in `release/NOTES.md`.
- **Image update awareness.** A background checker finds out, without pulling, whether a newer image exists for every app (store, custom, standalone containers): same tag with a new build, or a newer version tag. `GET /v2/app_management/compose/updates`, `POST /v2/app_management/compose/updates/check`, the message bus event `app-management:app:image-update-available`, and optional ntfy or JSON webhook. Settings under `[app]` in `/etc/casaos/app-management.conf`: `UpdateCheckEnabled`, `UpdateCheckInterval` (12h), `UpdateNotifyWebhook`, `UpdateNotifyFormat`. It only talks to the registries your apps already use.
- **Custom app update.** `PATCH /v2/app_management/compose/{id}` now updates custom and non-store apps by pulling the flagged services and recreating only those containers. Pinned tags are never rewritten.
- Dependencies raised, Go 1.26.12. govulncheck: 70 reachable findings before, 17 after (module level 132 to 26). What is left sits in the Docker and compose library stack, which cannot be raised without porting to compose-go v2.
- Echo 4.16.6 with `echo-jwt`; both routers set `e.IPExtractor` (trusting only loopback), with tests.
- Reproducible build, release workflow, Dependabot, actions on Node 24.

Full design, failure modes, the list of advisories left and report-only findings: [release/NOTES.md](release/NOTES.md).

## Build

`release/build.sh` builds `dist/linux-amd64-casaos-app-management-<version>.tar.gz` and its `.sha256`. It needs Go 1.26.12 and network access (`go generate`, modules). Reproducible run in Docker:

```bash
docker run --rm --platform linux/amd64 -e GOTOOLCHAIN=go1.26.12 -e GOFLAGS=-buildvcs=false \
  -e COMMIT="$(git rev-parse HEAD)" -e SOURCE_DATE_EPOCH="$(git log -1 --format=%ct)" \
  -v "$PWD":/src -w /src golang:1 release/build.sh
```

The header of the script lists the options.

## Release

Push a tag `v*` that matches `release/VERSION`. The workflow `.github/workflows/release-craig.yml` builds the tarball and uploads it, with its `.sha256`, to the GitHub release for that tag. Upstream's workflows are disabled (`*.disabled`).

## Install and update

This component is installed as part of the MyCasa release set, not on its own. On an existing CasaOS install:

```bash
curl -fsSLo update.sh https://raw.githubusercontent.com/craigmoyle/MyCasa/main/update.sh
sudo bash update.sh --check
sudo bash update.sh
```

See the [MyCasa README](https://github.com/craigmoyle/MyCasa#readme) for scope, what is tested, rollback, and the other components.
Binaries, services, config paths (`/etc/casaos`, `/var/lib/casaos`), Go module paths and release asset names keep the CasaOS names on purpose, so existing installs and updates keep working.

## Credits and licence

CasaOS was created by IceWhale Technology and its contributors. MyCasa keeps upstream's history and licence: Apache License 2.0, in [LICENSE](LICENSE). Not endorsed by IceWhale. Upstream: <https://github.com/IceWhaleTech/CasaOS-AppManagement>.
