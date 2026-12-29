#!/usr/bin/env bash
# Installs deskhat on Linux from a GitHub release:
#
#   curl -o- https://raw.githubusercontent.com/gadfly666/deskhat/<tag>/install.sh | bash
#
# The script installs the release it was fetched at. DESKHAT_VERSION picks
# another (e.g. DESKHAT_VERSION=v0.2.0). Run it again to update.
#
# It downloads the binary for this machine, checks it against the release's
# checksums, installs it to ~/.local/bin, and runs `deskhat shim install`
# (PROFILE=/dev/null skips that command's shell profile edit).

{ # the braces make bash read the whole script before running any of it

set -eu

DESKHAT_VERSION="${DESKHAT_VERSION:-v0.1.1}"
# Where releases are downloaded from; tests point it at a local server.
DESKHAT_RELEASE_URL="${DESKHAT_RELEASE_URL:-https://github.com/gadfly666/deskhat/releases/download}"

say() { printf 'deskhat install: %s\n' "$*"; }
die() { printf 'deskhat install: %s\n' "$*" >&2; exit 1; }

case "$DESKHAT_VERSION" in
  v[0-9]*.[0-9]*.[0-9]*) ;;
  *) die "DESKHAT_VERSION must look like v1.2.3, not '$DESKHAT_VERSION'" ;;
esac

os=$(uname -s)
[ "$os" = Linux ] || die "this script installs the Linux build; on macOS use: brew install gadfly666/tap/deskhat"

machine=$(uname -m)
case "$machine" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) die "no release build for this machine ($machine); build from source with: go install github.com/gadfly666/deskhat@$DESKHAT_VERSION" ;;
esac

command -v curl >/dev/null 2>&1 || die "curl is needed to download deskhat"

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    die "sha256sum (or shasum) is needed to check the download"
  fi
}

version=${DESKHAT_VERSION#v}
asset="deskhat_${version}_linux_${arch}"
base="$DESKHAT_RELEASE_URL/$DESKHAT_VERSION"
bindir="$HOME/.local/bin"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

say "downloading deskhat $DESKHAT_VERSION for linux/$arch"
curl -fsSL -o "$tmp/$asset" "$base/$asset" || die "could not download $base/$asset"
curl -fsSL -o "$tmp/checksums.txt" "$base/deskhat_${version}_checksums.txt" ||
  die "could not download the checksums of $DESKHAT_VERSION"

want=$(awk -v f="$asset" '$2 == f || $2 == "*" f {print $1}' "$tmp/checksums.txt")
[ -n "$want" ] || die "the checksums of $DESKHAT_VERSION don't list $asset"
got=$(sha256 "$tmp/$asset")
[ "$got" = "$want" ] || die "checksum mismatch for $asset (expected $want, got $got); nothing was installed"

mkdir -p "$bindir"
chmod 755 "$tmp/$asset"
mv -f "$tmp/$asset" "$bindir/deskhat"
say "installed $bindir/deskhat"

if ! command -v secret-tool >/dev/null 2>&1; then
  say "warning: secret-tool is missing, so tokens will be kept in files instead of the Secret Service."
  say "         Install it with: sudo dnf install libsecret"
fi

"$bindir/deskhat" shim install

}
