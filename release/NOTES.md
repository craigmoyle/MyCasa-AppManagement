# MyCasa-AppManagement: release and design notes

Known issues, limits and design notes for the fork. Newest release first.

# v1.3.12: the app grid reports each app's image version label, shown on app cards

The app grid reports each app's image version label, shown on app cards. Also sends the image when the main service is not listed first.

# v1.3.11: dependency update: gorilla/websocket 1

Dependency update: gorilla/websocket 1.5.3 (GHSA-w67g-5rqw-f597). Unused upstream files removed. No behaviour change intended.

# v1.3.10: an app's events are published in order

## v1.3.17

Security fixes.

## v1.3.16

Private data folders, stronger password storage, account-only shares and UI fixes.

## v1.3.15

Security and data-safety fixes.

## v1.3.14

Redundant code removed: nothing you used changes.

## v1.3.13

Starting or restarting an app recreates missing bind folders under /tmp, which is emptied at every boot.

## What was wrong
The dashboard card `Installing <App>` stayed after "Check then update". The cause is in MyCasa-UI (fixed in v0.4.32: it
read `name` from `app:update-end`, this service sends `app:name`). Found while reading the publishing side: `-begin`,
`-error` and pull progress were published from their own goroutines, so they could arrive after `-end`. A late progress
event brings a closed card back. This race was read in the code and shown in a unit test, not seen on a machine.

## What it does now
The install, update, settings-save and container-recreate paths publish `-begin`, progress, `-error` and `-end` one after
the other from one goroutine. A progress publish gives up after 5 s so a stuck message bus cannot stall a pull.

## Tested
`service/events_order_test.go` (failed before the fix).

# v1.3.9: an app that starts and then crashes is a failed update

## What was wrong
v1.3.8 treated "started" as success: a new image that crashed in a restart loop, or exited a few seconds later, ended
in a success message. Also, `up --wait` (compose 2.23.3) failed a one-shot service that exits 0 and that nothing waits
for with `service_completed_successfully`, which v1.3.8 answered by rolling the update back.

## What it does now (`service/compose_watch.go`)
After a custom update, store update or settings save, the containers the change created are watched for **60 s**.
Failure (`app:update-error` / `app:apply-changes-error` with service, exit code, restart count, three short log lines and
the previous image):
- exited with a non-zero code, or healthcheck `unhealthy`: at once;
- at the end of the window: restarting, or restarted and the current run is younger than 30 s. So any crash loop with a
  period under 60 s is caught, and one early restart followed by 30 s up is not.

Success: exit 0 (one-shots), a healthcheck still `starting` (the watch extends to 5 min, then succeeds), and containers
the change did not create (not judged). Compose no longer runs with `--wait`.

**No rollback once the new version has run**: it may have migrated data. Compose file and containers stay as they are.
The v1.3.8 restore remains for containers that never started. This includes failures compose itself reports after a
container ran (a dependency that exits or is unhealthy), which v1.3.8 rolled back.

## Limits
- A crash after the window, or a loop with a period over 60 s, still reads as success.
- A service that restarts until its database is ready and settles in the last 30 s is reported as failed (nothing is
  changed by that report). `depends_on: condition: service_healthy` avoids it.
- Stopping the app by hand during the window can be reported as a failure.
- The restart count has no exit code if the container was never seen stopped between two looks (2 s apart).
- A change that creates containers now takes at least 60 s to report success.
- Install and global setting changes are not watched. Install still uses `--wait`, with the one-shot problem above.
- Log lines have obvious `password=`/`token=`/URL credentials masked; this cannot catch every secret.

## Tested
`service/compose_watch_test.go` (failed before the fix).

# v1.3.8: a failed update brings the app back

## What was wrong (seen on a real machine, reproduced with v1.3.7 on a replica)
"Check then update" of a custom or non-newer-tag store app (`service/compose_update.go`, `pullAndRecreate`, since v1.3.4) called
compose `Up` directly. Install and settings save drop `devices:` the host does not have; this path did not. Jellyfin's store
compose lists Raspberry Pi devices (`/dev/vcsm`): the running container was removed, the new one could not start
(`error gathering device information while adding custom device`), and nothing restored it. The checker then said "up to
date" (the dead container has the new image).

**An app already in that state:** open its Settings and press Save (this also works on v1.3.7).

## What it does now
- Containers are only created through `ComposeApp.Up` / `ComposeApp.Create` (`service/compose_prepare.go`), which prepare the
  project in memory: missing devices dropped, missing bind directories made, NVIDIA runtime removed when configured, global
  env added to CasaOS-managed apps. The compose file is not rewritten.
- Callers: install (`Create`), settings save and store update (`PullAndApply`), custom update (`pullAndRecreate`), global
  setting change (`UpWithCheckRequire`), and the restores. Start, stop and restart act on existing containers and create nothing.
- Custom update, store update and settings save record the image ID each container runs before pulling. On failure the image
  name is moved back to that ID, the previous containers are recreated, and the error (`app:update-error` /
  `app:apply-changes-error`) says whether they are running, restored but stopped, restored on the new image, or not restored.
  After that the checker reports the update as available again.
- `PUT /v2/app_management/container/{id}` (legacy, not used by the UI's compose apps): a new container that failed to start
  made it remove the old one too. The old one is kept.
- Recreated containers keep their anonymous volumes (`Inherit`, as `docker compose up` does). Before, an image's `VOLUME`
  that the compose file did not map got an empty volume on every update or save.
- Anonymous and tmpfs volumes no longer fail install and settings save with `mkdir : no such file or directory`.
- A plain compose app (no `x-casaos`) no longer gets global env vars on a global setting change or settings save.

## Tested
`service/compose_rollback_test.go` (fake Docker host; failed before the fix). Replica (Debian 12, Docker 29.10.2, local
`registry:2`, app with `/dev/vcsm`): v1.3.7 leaves the container in Created; this build updates it, rolls a broken entrypoint
back to the old image (custom update, settings save, stopped app, legacy recreate), keeps the compose file byte-identical and
keeps anonymous volume data. Rollback checked on the containerd store and on classic overlay2.

## Limits
- A new image that starts and then crashes in a restart loop counts as started: no restore (compose behaviour).
- The restore needs the old image still on the host (`docker image prune` during an update removes it); the error says so.
- A missing device is dropped silently (logged): an unplugged USB stick at update time gives an app without it.
- Global setting changes re-create every app and only log a failure; no restore there.
- Install has no previous version to restore.
- The `failed to publish event ... /tmp/message-bus.sock` lines are noise: MyCasa's message bus has no such socket, and the
  event is then sent over HTTP.

# v1.3.7: install keeps `$`; Settings save keeps values; a failed save or update is reported and undone

## Install no longer eats `$`
- Install (Custom Install, Import, App Store) wrote the interpolated compose file without escaping, so the next load ate the
  `$`: `pa$word` became `pa`. Every `$` left after loading the request is now written `$$`, except a reference to a CasaOS
  variable (`$AppID`, `$PUID`, `$PGID`, `$TZ`, `$DefaultUserName`, `$DefaultPassword`), which is still filled in.
- Behaviour change: an API client that sends a reference to some other, unset variable (`$FOO`, `${FOO:-x}`) now gets the
  literal text `$FOO` in the container; before, it got an empty value.
- The form in MyCasa-UI must send a typed `$` as `$$` (its matching change).

## What was wrong (reproduced on a v0.4.24 release-set replica, AppManagement v1.3.6)
- `$` doubled on every Settings save (`$VALUE` -> `$$$$VALUE` in the file after two, `$$VALUE` in the container). The Settings
  YAML escapes `$` in `environment`, and the save escaped it again.
- `$` written as `$$` outside `environment` (command, labels, healthcheck, `x-casaos`) was saved unescaped and then eaten:
  `echo $$HOME` -> `echo `.
- A `KEY` with no value panicked the Settings GET (502): the app's settings could not be opened.
- A long hex value was written unquoted, the browser read it as a number and the form stayed blank (MyCasa-UI notes).
- "Check then update" of a store app wrote the file without escaping: `pa$$word` became `pa`, in the running container too.
- A failed image pull was swallowed (the store update rewrote the compose file to a tag it could not pull), and a failed
  `up` left the new, broken compose file and no running container.

## What it does now
- The Settings YAML and the update write escape every string value. The save keeps `$$`, treats a lone `$` as literal, and,
  outside `environment`, still interpolates `$AppID`, `$PUID`, `$PGID`, `$TZ`, `$DefaultUserName`, `$DefaultPassword`.
  Saving twice writes the same file.
- Update (store and custom apps): any image that cannot be pulled fails the update; compose file and containers stay.
- Settings save and install: a failed pull is only reported when the image is already on the host (locally built, registry
  offline, rate limited); with no local image it fails.
- A failed `up` restores the previous compose file, brings the previous containers up and ends in `app:apply-changes-error`
  / `app:update-error`. Errors reported inside the pull progress stream (rate limit, network) now count as failures.

## Behaviour changes
- The Settings YAML shows `$$` for a literal `$` in every field (before: only `environment`), so it is a valid compose file.
  API clients that send their own YAML: `$$` is one `$` (before, in `environment`, it stayed two).
- Some strings are now quoted in written files (`"-c"`, `"127.0.0.1"`). Same values.
- A store update now fails if any service of the app cannot be pulled, also one whose tag does not change.

## Files that are already damaged (nothing is rewritten automatically)
`sudo grep -nE '\$\$\$\$|:undefined' /var/lib/casaos/apps/*/docker-compose.yml`
- `$$$$` means two literal `$`. It may be on purpose. If you meant one, open Settings, remove the extra `$` in the value
  shown, and Save.
- A device `...:undefined`: clear the container field of that device and Save.
- Not detectable by search: lost `$`, removed `"`, text cut after `=`, a lost `:r` on a device, and `volumes`/`ports`
  dropped by saving a blank form. Compare with `docker-compose.yml.bak` next to the file (only the previous version) or
  your original.

## Limits
- Compose counts a restarting container as started, so a command that exits at once (with `restart: unless-stopped`) is not
  a failed `up`.
- Restoring uses the images as they are on the host: if the failed save pulled a newer image for the same tag, the restored
  containers run that one.

# v1.3.6: the request log no longer carries `?token=`

## What was wrong (reproduced on a v1.3.5 replica)
`route/v1.go:41` and `route/v2.go:69` installed `echo_middleware.Logger()`, which logs `${uri}`, the whole request URI. The UI opens the
container terminal at `/v1/container/<id>/terminal?token=<login token>`, so each use wrote a valid login token into
`journalctl -u casaos-app-management` (1 line per request in my test; 0 on the real replica, where nobody had used it).

## What it does now
`route/logger.go` (same file as MyCasa core): logs `${path}` instead of `${uri}`, same JSON fields otherwise, and redacts what could
still carry a secret (a `?query` echoed in an error, `token|key|password|secret|authorization=value`). Echo JSON-escapes the fields, so
a crafted path cannot forge a second log line. Tests (`route/logger_test.go`): nine hostile URLs plus Authorization/Referer/Cookie
headers, and both routers. They failed on the default logger first.

Replica: `token=ey` in the AppManagement journal after a container-terminal request with `?token=`: 1 -> 0; the line shows
`"path":"/v1/container/nonexistent/terminal"`.

## Limits
- UserService and LocalStorage have the same default logger; not changed here.
- The terminal still sends the token in the URL (the Gateway and browser history see it); only the log stopped keeping it.

# v1.3.5: "Check then update" never downgrades

## What was wrong (reproduced on a replica with a local registry, v1.3.4 build)
`PATCH /v2/app_management/compose/{id}` (the UI's "Check then update", which sends no `force`) on a store app that is
still "controlled" rewrote the image of every service with the store compose's image, unless the store image ended in
`latest`. A local tag different from the store's was reset to the store's pin: with the app on `app:1.2.0` and the store
pinning `app:1.0.0` the container went back to 1.0.0 and the compose file was rewritten (image, `$PUID`/`$TZ`/`$AppID`
baked in, `.bak` written). `IsUpdateAvailable` was `localTag != storeTag`, so a newer local tag also showed as "update available".

Which apps are exposed: saving Settings marks the app `is_uncontrolled` when its MAIN service tag differs from the store's,
and v1.3.4 treats those as custom apps (no downgrade; verified). A store app is still exposed when that flag is false while
a tag differs: the store lookup failed or the app was missing from the catalog at save time, a bumped tag on a non-main
service, or a compose file edited by hand.

## What it does now
- A store app is updated through the store flow (store image written to the compose file, pull, apply) only for services
  whose store tag is STRICTLY newer than the local one: same repository, same tag shape (`pkg/imageupdate.CompareImageTags`,
  the version rules of the newer-tag check below), no prerelease, no `latest`, no `@sha256` pin.
- Everything else follows the custom flow: services the image checker flagged (`update_available`, kind digest) are pulled and
  only their containers recreated; compose file, volumes, env untouched. A newer tag in the registry (kind tag) is explained
  in the message. If the local tag is newer than the store's, the answer says so
  (`compose app is up to date. ... is newer than the store's ...: left as it is.`).
- `force=true` pulls every image service (like for custom apps) and applies store tags that are strictly newer. It never
  overwrites a tag that is not older. To go back to a tag, edit it in Settings.
- `IsUpdateAvailable` (the `update_available` flag of the app list) uses the same rule (store tag strictly newer, any service).
  `latest` main tags still use the digest check.
- The route no longer asks the 1 h cached `IsUpdateAvailable` before a store update (a stale `false` could swallow a click).
- An app that is in two configured stores resolved to a random store on every call (Go map order), so the same click could
  compare against different pins or fail `ErrComposeAppNotMatch`. `ComposeApp` and `Catalog` now use the config order, first
  store wins.

## What the UI shows (not changed here, MyCasa-UI)
- `PATCH` answers 200 right away; the real work is async. Success and failure both end in `app:update-end`; the failure
  additionally sends `app:update-error` with `message` (this build already sent it).
- UI `AppSection.vue` `app:update-error` handler reads `this.item.id` (no `item` there: TypeError, swallowed) and
  `Properties['error']` (the event has `message`), so a failed update shows nothing. `CoreService.vue` has no handler.
- UI `AppCard.vue` `app:update-end` shows "{name} is the latest version!" whenever `docker:image:updated` is not `'true'`.
  The compose update path never sets that property (only the v1 container update does), so EVERY compose update, successful
  or failed, ends with that toast and the app list is not reloaded.
- `ComposeApp.Pull` (store flow) swallows pull errors (publishes `docker:image:pull-error` and continues); `PullAndApply`
  sets `success = true` before looking at the `Up` error, so a failed `Up` does not restore the old compose file.
  Not changed: Settings save shares that code, and a failed save keeping the edit is what you may rely on.


# v1.3.4: image update awareness

Adds a background checker that tells you when a newer Docker image exists for the apps you run. It only looks
(anonymous registry requests); it never pulls, recreates or edits anything.

- `GET  /v2/app_management/compose/updates`: cached result of the last run (no registry traffic).
- `POST /v2/app_management/compose/updates/check`: starts a run (202). Optional body `{"app_id":"name"}` re-checks one app.
  Idempotent while a full run is in progress. Both routes sit behind the normal JWT middleware.
- Message bus event `app-management:app:image-update-available` (properties `app:name`, `app:title`, `image:name`,
  `image:current`, `image:latest`, `image:kind`). Sent once per (app, image, latest digest-or-tag); what was announced is persisted.
- Config (`[app]` in `/etc/casaos/app-management.conf`, all optional, see the sample): `UpdateCheckEnabled = true`,
  `UpdateCheckInterval = 12h` (minimum 1h), `UpdateNotifyWebhook =` (empty = off), `UpdateNotifyFormat = ntfy|json`.
  The webhook URL is only read from the file; only its host is ever logged (ntfy topics are secrets).
- State: `/var/lib/casaos/app-management/image-updates.json` (0600, written atomically). Delete it to forget results and
  notifications (everything pending is announced again at the next run).
- Schedule: first run about 2 minutes after start (random +0-30 s), then every interval, never overlapping. A re-check of one
  app runs after it is installed, updated (`PATCH /compose/{id}`), has its settings applied, or is uninstalled.
  SIGTERM/SIGINT stops the scheduler (waits up to 5 s for the state file) and exits.

## Updating custom / non-store apps (`PATCH /v2/app_management/compose/{id}`)
Store apps (installed from a store, not `is_uncontrolled`, still present in the store) use the store flow when the store tag is
strictly newer (v1.3.5: before, store images were always written to the compose file, pulled and applied). Everything else (custom apps, `is_uncontrolled`, plain `docker compose up`
projects that `ComposeService.List` returns) is a *custom* app and now updates too, using the checker's last result:

- services flagged `update_available` (kind `digest`) are pulled and the project is brought up with
  `compose up -d` semantics limited to those services: only their containers are recreated when the image changed, other
  services, volumes, ports, env and the compose file stay as they are. No checker result for the app (checker off or not run
  yet) or `?force=true`: every service that has an `image:` is pulled.
- `newer_tag_available` (kind `tag`) never changes anything (pinned tags are not rewritten): the answer is 200 with a message
  that a newer tag exists and the compose file must be edited. The checker result stays. If a digest update is applied in the
  same call, the message is appended to the normal "being updated" text.
- nothing flagged: 200 `compose app is up to date`.
- Events are the usual update ones (`app:update-begin|end|error`, `docker:image:pull-*`, `docker:container:start-*`,
  `app:install-progress`); a failed pull leaves the containers untouched. After success the single-app re-check runs.
- An app that is already being updated is rejected with 409 (store and custom apps); the flag is always cleared when the
  update ends, also on failure.
- Containers of a plain compose project created by a different compose version may carry other config-hash labels; only the
  pulled services are ever recreated, the rest is left alone even then.
- Treating `is_uncontrolled` store apps as custom is a change: before, `PATCH` rewrote their images from the store.

## What is checked
Every compose app `ComposeService.List` returns (store, custom, `is_uncontrolled`) with ALL its services that have an `image:`,
plus standalone containers (the ones the app grid shows as apps: no `com.docker.compose.project` label), `app_id` = container name.

- Local digest: the RepoDigests entry (same repository) of the image the app's container ACTUALLY runs (container image ID);
  with no container (never started) the local image by name.
- `update_available` (kind `digest`): registry digest for the same tag != the local digest. The registry is asked with
  `HEAD /v2/<repo>/manifests/<tag>` and an Accept covering OCI index, manifest list, OCI manifest and Docker v2 manifest, so
  multi-arch tags return the INDEX digest, which is what RepoDigests holds after a pull (no per-platform false positives).
  If HEAD gives no digest header or 405, it falls back to GET and hashes the body.
- `newer_tag_available` (kind `tag`): only when the digest check says up to date AND the tag parses as a version
  (`v?MAJOR[.MINOR[.PATCH[.BUILD]]]` + optional label suffix such as `-alpine`, `-ls289`, `ubu2604-ls53`). Tags come from
  `/v2/<repo>/tags/list?n=1000` (Link pagination, max 20 pages). Only tags of the same shape are compared: same `v`
  prefix, same number of numeric components, same suffix pattern with digit runs masked (`16.2-alpine` only sees
  `*-alpine`, never `16.4`; `5.12.0-ls289` sees `-ls#`). The highest strictly greater one wins. Numeric components compare
  first, then the numbers inside the suffix (`ls289` -> `ls290`). Prerelease-looking suffixes (alpha, beta, rc, pre, dev,
  nightly, snapshot, canary, edge, ...) are ignored unless the current tag is one. `latest`, `stable`, `main`, hashes,
  `sha-...`: never compared by version, digest only.
- A digest update on a pinned tag wins over a newer tag for the same service (it is what "Check then update" fixes).

## Registries
Docker Hub (`registry-1.docker.io`, `library/` for official images), ghcr.io, lscr.io (redirect to ghcr, followed by hand so
the token for the new host is used), quay.io, gcr/k8s style, and any registry that answers the standard
`Www-Authenticate: Bearer realm=...,service=...,scope=...` challenge to an anonymous request. HTTP(S)_PROXY is honoured;
every request has a 20 s timeout; one run is capped at 20 minutes. Requests to one registry are sequential with a 250 ms
pause; 429/503 honour `Retry-After` (capped at 30 s) with up to 3 retries, then the registry is skipped for the rest of the run.
TLS verification is ON. The old `pkg/docker/digest.go` (still used by the existing "is update available" paths and v1 pulls)
still has `InsecureSkipVerify: true`; it was left alone on purpose (existing behaviour), the new checker does not use it.
Plain HTTP is used ONLY for loopback registries (`localhost`, `127.0.0.0/8`, `::1`; https first, http as fallback), like Docker's own
default insecure-registry rule. Any other plain-HTTP or self-signed registry is `error` (not supported).

## Failure modes (what you will see)
| Situation | Result |
|---|---|
| private registry / anonymous token refused / `Basic` challenge / 403 | `unknown`, message `registry requires login` (credentials are not supported) |
| image or tag not in the registry (locally built, deleted, Hub private repo answers 401/404) | `unknown`, `image not found in registry ...` |
| local image has no RepoDigests (built locally, loaded from tar, pulled by id, `@sha256` pinned) | `unknown` with a message |
| network error, timeout, 5xx, rate limit (429) that survives the retries | `error` with the reason |
| tag list fails or has more than 20 pages | digest verdict kept; `message` says the newer-tag check was skipped |
| run budget (20 min) exhausted | remaining services `error` |
| digest changed because the maintainer rebuilt the index (new attestation/arch) though your platform layers did not | reported as `update_available` (index-level compare). The pull is then a no-op |
| tag shape heuristics | will miss odd schemes (calendar tags mixed with semver in one repo, renamed variants) and cannot know about breaking major jumps: `16.2` reports `16.4`, and `17` if the repo has a `17` of the same shape |
| container created from a moved tag (old image now untagged) | RepoDigests may be empty there: `unknown` until the app is updated |
| an app literally named `updates` | its `GET /compose/updates` is shadowed by the new route (`/compose/{id}` still works for others) |
| `UpdateCheckEnabled = false` | no schedule, no network; POST check answers 202 `update check is disabled`; GET still returns the last stored results |

Docker Hub anonymous limits: HEAD manifest requests do not count as pulls; `tags/list` is rate limited (~1500/min seen). Many
apps with different repositories cost 2-3 requests per repository per run.

# v1.3.3: dependency uplift (security rebuild of v0.4.10-alpha2)

Base: upstream tag `v0.4.10-alpha2` (what the CasaOS installer ships). Built with Go 1.26.12, amd64 only.
Version `v1.3.3` is the next patch above upstream's highest tag (`v1.3.2-alpha2`).

## What changed
- Dependency uplift (see `go.mod`): echo 4.10.2 -> 4.16.6 (+ echo-jwt/v4 4.4.0), x/net, x/crypto, x/text, x/sys, x/oauth2,
  grpc 1.83.2, protobuf, otel, jwt/v4 4.5.2, kin-openapi 0.114 -> 0.149, go-getter 1.7.0 -> 1.8.6,
  containerd 1.7.7 -> 1.7.27, docker/docker + docker/cli 24.0.7 -> 24.0.9, docker/distribution, klauspost/compress, xz,
  brotli, go-jose, aws-sdk-go-v2 and the transitive modules they pull in. `go` directive 1.21 -> 1.26.0.
  CasaOS-Common stays pinned at v0.4.8-alpha19.
- Echo >= 4.16 no longer trusts `X-Forwarded-For` in `RealIP()` by default. Both routers (v1, v2) now set
  `e.IPExtractor = echo.ExtractIPFromXFFHeader(TrustLinkLocal(false), TrustPrivateNet(false))`, so only loopback proxies are
  trusted and a request proxied by the Gateway keeps its real client IP. Without it every proxied request would look
  like loopback and skip JWT. `route/ip_test.go` covers it (it fails if the extractor is removed). Side effect: a LAN peer
  can no longer pass as loopback via `X-Real-IP`, which echo 4.10 honoured.
- `fmt.Errorf(message)` in `service/image.go` now `fmt.Errorf("%s", message)` (go vet, now enforced because of the go directive).
- `AppManagementVersion` constant 0.4.5 -> 1.3.3.

## Pins that could not move (documented, not fixed)
govulncheck (symbol level, Go 1.26.12): 70 reachable findings before, 17 after (module level: 132 -> 26).
Everything left sits in the Docker/compose library stack, which is frozen by `docker/compose/v2 v2.23.3`:

- compose >= 2.24 requires `compose-spec/compose-go/v2`; this repo uses compose-go v1 types and loader throughout
  (`service/`, `model/`, `route/v2/`, `cmd/validator`). Moving is a rewrite of the compose model code, not a version bump.
- compose 2.23.3 does not compile against `docker/docker` or `docker/cli` 25+ (RestartPolicyMode, `container.RunExec`,
  `ContainerAPIClient` changed), and `buildx` 0.12.0 does not compile against `buildkit` >= 0.13.0 final
  (`detect.Exporter` arity). `buildkit` 0.13.0-beta1 does not compile against `containerd` >= 1.7.28
  (`FetchTokenResponse.ExpiresIn` renamed). So containerd stops at 1.7.27 and docker/cli/buildx/buildkit stay put.
- Overrides kept in `go.mod`: `otelgrpc` pinned to v0.49.0 (buildkit uses its removed interceptors; go-getter's
  cloud deps would otherwise force 0.63) and `distribution/reference` v0.5.0 (the patched `docker/distribution`
  needs `SplitHostname`, which reference 0.6 dropped).

Reachable findings left (all trace through compose/buildkit/containerd library packages that this service links but
only uses as a Docker client; it does not run a containerd/CRI/buildkit/moby daemon):

| Module | Advisory | Fixed in | Title |
|---|---|---|---|
| `github.com/containerd/containerd` v1.7.27 | GO-2025-4100 | v1.7.29 | containerd affected by a local privilege escalation via wide permissions on |
| `github.com/containerd/containerd` v1.7.27 | GO-2025-4108 | v1.7.29 | containerd CRI server: Host memory exhaustion through Attach goroutine leak |
| `github.com/containerd/containerd` v1.7.27 | GO-2026-5378 | v1.7.32 | containerd user ID handling bypass allows runAsNonRoot evasion in |
| `github.com/containerd/containerd` v1.7.27 | GO-2026-5475 | v1.7.33 | containerd image-triggered runtime DoS via unbounded group parsing in |
| `github.com/containerd/containerd` v1.7.27 | GO-2026-5758 | v1.7.33 | containerd CRI — image-config `LABEL` flows to restart-monitor `binary://` |
| `github.com/containerd/containerd` v1.7.27 | GO-2026-6444 | v1.7.35 | containerd: CRI ExecSync Goroutine Leak Leads to Node-Level Denial of |
| `github.com/containerd/containerd` v1.7.27 | GO-2026-6597 | v1.7.36 | Containerd has image-pull DoS via crafted OCI index graph amplification in |
| `github.com/containerd/containerd` v1.7.27 | GO-2026-6796 | v1.7.35 | containerd: Unpack DoS via repeated opaque whiteouts in |
| `github.com/docker/buildx` v0.12.0 | GO-2025-3527 | v0.21.3 | buildx allows a possible credential leakage to telemetry endpoint in |
| `github.com/docker/compose/v2` v2.23.3 | GO-2025-4077 | v2.40.2 | Docker Compose Vulnerable to Path Traversal via OCI Artifact Layer |
| `github.com/docker/docker` v24.0.9+incompatible | GO-2025-3829 | v25.0.13+incompatible | Moby firewalld reload removes bridge network isolation in |
| `github.com/mholt/archiver/v3` v3.5.1 | GO-2024-2698 | no fix | Archiver Path Traversal vulnerability in github.com/mholt/archiver |
| `github.com/mholt/archiver/v3` v3.5.1 | GO-2025-3605 | no fix | Vulnerable to Path Traversal via Crafted ZIP File in |
| `github.com/moby/buildkit` v0.13.0-beta1.0.20231023114302-d5c1d785b042 | GO-2026-4858 | v0.28.1 | BuildKit's Malicious frontend can cause file escape outside of storage root |
| `github.com/moby/buildkit` v0.13.0-beta1.0.20231023114302-d5c1d785b042 | GO-2026-4859 | v0.28.1 | BuildKit Git URL subdir component can cause access to restricted files in |
| `github.com/moby/buildkit` v0.13.0-beta1.0.20231023114302-d5c1d785b042 | GO-2026-6255 | v0.31.1 | BuildKit: Custom frontend could bypass Seccomp/AppArmor in |
| `github.com/nwaples/rardecode` v1.1.3 | GO-2025-4020 | no fix | DoS risk due to unrestricted RAR dictionary sizes in |
Not reachable at symbol level but still in the module graph (fix blocked by the same stack):
docker/docker (GO-2024-3005, GO-2026-7067 and daemon-side advisories with no fix), docker/cli GO-2026-4610 (Windows only),
docker/distribution GO-2026-6778 is fixed. `archiver/v3` and `rardecode` have no upstream fix (pulled in by CasaOS-Common's file utils).
To clear the list: port the compose code to compose-go v2 and compose >= 2.40.2, which brings cli 29, docker 28+, buildkit >= 0.31.

## Report-only (not changed in this release)
- Terminal WebSocket (`route/v1/docker.go`): accepts the JWT as `?token=` in the URL (token ends up in logs/history) and
  uses `CheckOrigin: true`, so any web page can open it from a browser that has a token.
- go-getter (`pkg/utils/downloadHelper`) fetches the app store URL with every scheme go-getter supports (git, file, s3, gcs, http...);
  a user-supplied store URL is not restricted to https.
- Event publishing to the message bus goes over its local socket (`/tmp/message-bus.sock`) and is not authenticated; any local process can publish.
- The v1 JWT lookup also accepts `?token=` for all v1 routes.

## Build
`release/build.sh` (see header) builds `linux-amd64-casaos-app-management-v1.3.3.tar.gz` with the upstream layout. The binaries are
not UPX-packed (about 89 MB instead of 14 MB). `codegen/` is generated at build time with oapi-codegen v1.12.4;
the message bus spec is pinned to MessageBus v0.4.4-3-alpha2 with a checksum (upstream pulled the moving `main`).
