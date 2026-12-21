# Release notes: CasaOS-AppManagement v1.3.3 (security rebuild of v0.4.10-alpha2)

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
- Event publishing to the message bus goes over its local socket (`/tmp/message-bus.sock` in the hardening notes) and is not authenticated; any local process can publish.
- The v1 JWT lookup also accepts `?token=` for all v1 routes.

## Build
`release/build.sh` (see header) builds `linux-amd64-casaos-app-management-v1.3.3.tar.gz` with the upstream layout. The binaries are
not UPX-packed (about 89 MB instead of 14 MB). `codegen/` is generated at build time with oapi-codegen v1.12.4;
the message bus spec is pinned to MessageBus v0.4.4-3-alpha2 with a checksum (upstream pulled the moving `main`).
