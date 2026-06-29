#!/usr/bin/env bash
#
# Build & push the Lathe container image and Helm chart to an OCI registry.
#
# The registry "root" is your project path (registry host + project), e.g.
# harbor.example.com/lathe. The image and chart are pushed to DISTINCT paths so
# their tags don't collide (an image and a chart are both OCI artifacts):
#
#   image:  <root>/<image-name>:<version>          (image-name default: lathe)
#   chart:  <root>/<chart-subpath>/lathe:<chartver>  (chart-subpath default: charts)
#
# The <version> is used as the image tag and as the chart's appVersion (so the
# chart's image.tag default, .Chart.AppVersion, lines up). The chart's own
# version comes from Chart.yaml unless you pass --chart-version.
#
# Usage:
#   scripts/release.sh [options] [<registry-root>] [<version>]
#
# Arguments (or environment):
#   <registry-root>   $LATHE_REGISTRY    e.g. harbor.example.com/lathe   (required)
#   <version>         $LATHE_VERSION     image tag + chart appVersion
#                                        (default: appVersion in Chart.yaml)
#
# Options (or environment):
#   --image-only                            build/push only the image
#   --chart-only                            package/push only the chart
#   --platforms <list>   $LATHE_PLATFORMS   buildx platforms
#                                           (default: linux/amd64,linux/arm64)
#   --image-name <name>  $LATHE_IMAGE_NAME  image repo under the root (default: lathe)
#   --chart-subpath <p>  $LATHE_CHART_SUBPATH  OCI subpath for the chart (default: charts)
#   --chart-version <v>  $LATHE_CHART_VERSION  chart 'version' (default: Chart.yaml)
#   --latest                                also tag/push the image as :latest
#   --no-push                               build locally only (image: host arch, --load)
#   -h, --help
#
# Requires docker (with buildx), helm, and git. Log in first:
#   docker login <registry-host>
#   helm registry login <registry-host>
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CHART_DIR="$REPO_ROOT/charts/lathe"

die() { echo "error: $*" >&2; exit 1; }

usage() {
  sed -n '2,/^set -euo pipefail/p' "${BASH_SOURCE[0]}" | sed '$d; s/^#\{0,1\} \{0,1\}//'
  exit "${1:-0}"
}

# --- defaults from environment ---
REGISTRY="${LATHE_REGISTRY:-}"
VERSION="${LATHE_VERSION:-}"
PLATFORMS="${LATHE_PLATFORMS:-linux/amd64,linux/arm64}"
IMAGE_NAME="${LATHE_IMAGE_NAME:-lathe}"
CHART_SUBPATH="${LATHE_CHART_SUBPATH:-charts}"
CHART_VERSION="${LATHE_CHART_VERSION:-}"
DO_IMAGE=1
DO_CHART=1
PUSH=1
LATEST=0

# --- parse arguments ---
POSITIONAL=()
while [ $# -gt 0 ]; do
  case "$1" in
    --image-only)    DO_CHART=0 ;;
    --chart-only)    DO_IMAGE=0 ;;
    --platforms)     PLATFORMS="${2:?--platforms needs a value}"; shift ;;
    --image-name)    IMAGE_NAME="${2:?--image-name needs a value}"; shift ;;
    --chart-subpath) CHART_SUBPATH="${2:?--chart-subpath needs a value}"; shift ;;
    --chart-version) CHART_VERSION="${2:?--chart-version needs a value}"; shift ;;
    --latest)        LATEST=1 ;;
    --no-push)       PUSH=0 ;;
    -h|--help)       usage 0 ;;
    --*)             die "unknown option: $1 (see --help)" ;;
    *)               POSITIONAL+=("$1") ;;
  esac
  shift
done
[ "${#POSITIONAL[@]}" -ge 1 ] && REGISTRY="${POSITIONAL[0]}"
[ "${#POSITIONAL[@]}" -ge 2 ] && VERSION="${POSITIONAL[1]}"
[ "${#POSITIONAL[@]}" -le 2 ] || die "too many arguments (see --help)"

# --- resolve + validate ---
[ -n "$REGISTRY" ] || die "registry root required (arg 1 or \$LATHE_REGISTRY), e.g. harbor.example.com/lathe — see --help"
REGISTRY="${REGISTRY%/}"

if [ -z "$VERSION" ]; then
  VERSION="$(awk -F'"' '/^appVersion:/ {print $2; exit}' "$CHART_DIR/Chart.yaml")"
  [ -n "$VERSION" ] || die "no <version> given and appVersion not found in $CHART_DIR/Chart.yaml"
fi

command -v helm >/dev/null || die "helm not found"
[ "$DO_IMAGE" = 0 ] || command -v docker >/dev/null || die "docker not found"

COMMIT="$(git -C "$REPO_ROOT" rev-parse --short HEAD 2>/dev/null || echo unknown)"
IMAGE_REF="$REGISTRY/$IMAGE_NAME:$VERSION"
EFFECTIVE_CHART_VERSION="${CHART_VERSION:-$(awk '/^version:/ {print $2; exit}' "$CHART_DIR/Chart.yaml")}"

echo "==> registry : $REGISTRY"
echo "==> version  : $VERSION (commit $COMMIT)"
[ "$DO_IMAGE" = 1 ] && echo "==> image    : $IMAGE_REF${LATEST:+ + :latest}"
[ "$DO_CHART" = 1 ] && echo "==> chart    : $REGISTRY/$CHART_SUBPATH/lathe:$EFFECTIVE_CHART_VERSION (appVersion $VERSION)"
[ "$PUSH" = 1 ] || echo "==> --no-push: building locally, not pushing"
echo

# --- image ---
if [ "$DO_IMAGE" = 1 ]; then
  tags=(-t "$IMAGE_REF")
  [ "$LATEST" = 1 ] && tags+=(-t "$REGISTRY/$IMAGE_NAME:latest")
  if [ "$PUSH" = 1 ]; then
    echo "==> docker buildx build --push ($PLATFORMS)"
    docker buildx build --platform "$PLATFORMS" \
      --build-arg VERSION="$VERSION" --build-arg COMMIT="$COMMIT" \
      "${tags[@]}" --push "$REPO_ROOT"
  else
    echo "==> docker buildx build --load (host arch)"
    docker buildx build \
      --build-arg VERSION="$VERSION" --build-arg COMMIT="$COMMIT" \
      "${tags[@]}" --load "$REPO_ROOT"
  fi
  echo
fi

# --- chart ---
if [ "$DO_CHART" = 1 ]; then
  WORKDIR="$(mktemp -d)"
  trap 'rm -rf "$WORKDIR"' EXIT
  pkg_args=(--app-version "$VERSION" --destination "$WORKDIR")
  [ -n "$CHART_VERSION" ] && pkg_args+=(--version "$CHART_VERSION")
  echo "==> helm package (appVersion $VERSION)"
  helm package "$CHART_DIR" "${pkg_args[@]}" >/dev/null
  tgz="$WORKDIR/lathe-$EFFECTIVE_CHART_VERSION.tgz"
  [ -f "$tgz" ] || die "expected packaged chart at $tgz"
  if [ "$PUSH" = 1 ]; then
    echo "==> helm push -> oci://$REGISTRY/$CHART_SUBPATH"
    helm push "$tgz" "oci://$REGISTRY/$CHART_SUBPATH"
  else
    echo "    packaged $(basename "$tgz") (not pushed)"
  fi
  echo
fi

echo "Done."
if [ "$DO_CHART" = 1 ] && [ "$PUSH" = 1 ]; then
  echo "Install with:"
  echo "  helm install lathe oci://$REGISTRY/$CHART_SUBPATH/lathe --version $EFFECTIVE_CHART_VERSION \\"
  echo "    --set image.repository=$REGISTRY/$IMAGE_NAME --set image.tag=$VERSION"
fi
