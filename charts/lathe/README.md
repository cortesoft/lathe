# Lathe Helm chart

Deploy the **Lathe server** — the offline, static web app that serves a stored
tutorial library — to Kubernetes. Generation is never part of this; it always
happens in your coding-agent session. The chart just runs `lathe serve` with the
container config from the repo's `Dockerfile`.

It supports:

- **Tutorials from git** — a [`git-sync`](https://github.com/kubernetes/git-sync)
  sidecar clones/polls a repo holding your committed `~/.lathe` library and keeps
  it fresh (picked up live, no restart). HTTPS or SSH credentials optional.
- **Tutorials from a PVC** — an existing volume you populate out of band, or one
  the chart creates.
- **Per-user reading progress** on its own writable volume (PVC, existing claim,
  or ephemeral), kept **outside** the read-only tutorials mount.
- **Ingress** with optional auth — nginx basic auth (single- or multi-user) or
  bring-your-own (`auth.type=custom`, e.g. oauth2-proxy), forwarding the
  authenticated username for per-user progress.

## Prerequisites

1. Build and push the image (from the repo root) to a registry your cluster can pull:
   ```bash
   docker build -t <registry>/lathe:<tag> .
   docker push <registry>/lathe:<tag>
   ```
2. Set `image.repository` / `image.tag` accordingly.

### Publishing image + chart together

`scripts/release.sh` builds/pushes the image and packages/pushes the chart to an
OCI registry, keeping them at non-colliding paths
(`<root>/<image>` and `<root>/<chart-subpath>/lathe`):

```bash
# registry root by arg or $LATHE_REGISTRY; version by arg or $LATHE_VERSION
# (defaults to the chart's appVersion). Run --help for all options.
scripts/release.sh harbor.example.com/lathe 0.1.0
```

It builds multi-arch by default, stamps the image version, and prints the
matching `helm install` command. `--no-push` builds locally; `--image-only` /
`--chart-only` do one half.

## Quick start

```bash
# git-synced library, ephemeral tutorials cache, progress on a PVC
helm install lathe ./charts/lathe \
  --set image.repository=<registry>/lathe --set image.tag=<tag> \
  --set tutorials.gitSync.enabled=true \
  --set tutorials.gitSync.repo=https://github.com/you/my-lathe.git
```

Then `kubectl port-forward svc/lathe 8080:80` and open <http://localhost:8080>,
or enable ingress.

## Tutorials source

The server reads tutorials (read-only) from a path computed for you and exported
as `LATHE_TUTORIALS_DIR`.

| Goal | Values |
| --- | --- |
| git-synced, ephemeral cache | `tutorials.gitSync.enabled=true`, `tutorials.gitSync.repo=…`, `tutorials.storage.type=emptyDir` (default) |
| git-synced, persisted | …`tutorials.storage.type=pvc` (or `existingClaim`) |
| existing PVC, no git | `tutorials.gitSync.enabled=false`, `tutorials.storage.type=existingClaim`, `tutorials.storage.existingClaim=…` |
| new empty PVC, no git | `tutorials.storage.type=pvc` |

A committed `~/.lathe` repo keeps tutorials under `tutorials/`, which is
`tutorials.gitSync.subPath` (default `tutorials`). For a non-git PVC, set
`tutorials.subPath` if your layout nests them; empty means the volume root *is*
the tutorials directory.

**git credentials** (when `gitSync.enabled`):

- HTTPS — inline `credentials.username` / `credentials.password` (a Secret is
  created), or `credentials.existingSecret` with `usernameKey`/`passwordKey`.
- SSH — `credentials.ssh.enabled=true` and `credentials.ssh.existingSecret`
  (a Secret with an `ssh` private key and, when `knownHosts=true`, a
  `known_hosts` key).

## Progress storage

| Goal | Values |
| --- | --- |
| persisted (default) | `progress.storage.type=pvc` |
| existing PVC | `progress.storage.type=existingClaim`, `progress.storage.existingClaim=…` |
| ephemeral | `progress.storage.type=emptyDir` (lost on restart) |
| disabled | `progress.enabled=false` (saving off) |

Progress lives at `LATHE_PROGRESS_DIR` (`/var/lib/lathe/progress`), deliberately
outside `~/.lathe` so the whole library can be one read-only/git-synced mount.

## Ingress & auth

```yaml
ingress:
  enabled: true
  className: nginx
  hosts: [{ host: lathe.example.com, paths: [{ path: /, pathType: Prefix }] }]
  tls: [{ secretName: lathe-tls, hosts: [lathe.example.com] }]
  auth:
    type: basic            # none | basic | custom
```

- **none** — no auth (only behind a trusted network; everyone shares the
  `default` progress bucket, and web deletes are possible if
  `tutorials.readOnly=false`).
- **basic** — nginx HTTP basic auth. Inline single user
  (`auth.basic.username`/`password`) or `auth.basic.existingSecret` (htpasswd,
  key `auth`). Per-user progress requires forwarding the username
  (`auth.basic.forwardUser=true`), which uses an nginx **configuration-snippet** —
  **disabled by default** on many controllers (`allow-snippet-annotations=false`).
  A single user doesn't need it (the `default` bucket is that user).
- **custom** — bring your own via `auth.custom.annotations` (e.g. oauth2-proxy:
  `auth-url` + `auth-response-headers: X-Forwarded-User`). The snippet-free way
  to do **multi-user** per-user progress — set `config.trustUserHeader=true`
  once your auth injects the header *and* strips client copies.

### How the username header is trusted (no spoofing)

The server only believes `config.userHeader` when the chart marks it trusted;
otherwise it sets `LATHE_USER_HEADER=""` and **ignores** the header, so a logged-in
user can't forge `X-Forwarded-User: someone-else`. It's trusted automatically for
`basic` + `forwardUser=true` (the snippet sets it to `$remote_user`, overriding
any client copy), or when you explicitly set `config.trustUserHeader=true` (do
this for `custom` auth that injects the header **and** strips client copies). In
every other case progress collapses to the shared `default` bucket — correct and
safe for single-user. Whatever injects the username must use `config.userHeader`,
and the ingress must **preserve the `Host` header** (the save endpoint uses a
same-origin check against it).

## Security

- Runs as non-root **uid/gid 10001** with a read-only root filesystem and all
  capabilities dropped. `podSecurityContext.fsGroup=10001` lets the git-sync
  sidecar (writer) and the app (reader) share the tutorials volume, and makes a
  PVC writable by the container user.
- Mount tutorials **read-only** (`tutorials.readOnly=true`, default): the server
  then auto-disables its destructive delete endpoint and hides the button.
- The server makes no Kubernetes API calls; the ServiceAccount token is not
  mounted.

## Validate before installing

```bash
helm lint ./charts/lathe
helm template lathe ./charts/lathe -f my-values.yaml | kubectl apply --dry-run=server -f -
```

## Scaling

The default update `strategy` is `Recreate` because the default progress PVC is
`ReadWriteOnce` and a rolling update's surge Pod can't co-mount it. To run
`replicaCount>1` (or use `RollingUpdate`), back progress — and any shared
tutorials PVC — with `ReadWriteMany` storage; the chart errors otherwise. Each
git-sync + emptyDir Pod keeps its own tutorials copy, so that scales without RWX.

## Limitations

- Custom (user-authored) **voice** specs render their name but not the expandable
  full spec, since the voices dir isn't mounted in the decoupled layout; built-in
  voices are unaffected.
