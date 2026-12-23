#!/usr/bin/env bash
# Releases deskhat. Run it from a clean main branch:
#
#   scripts/release.sh [--dry-run] vMAJOR.MINOR.PATCH
#
# Steps:
#   1. Run the tests.
#   2. Pin install.sh and the README's install line to the new tag, commit,
#      tag, and push.
#   3. Build and publish the Linux binaries and checksums with GoReleaser.
#   4. Point the Homebrew tap's formula at the tag's source tarball.
#
# The GitHub token comes from `gh auth token`. Run in the owner's workspace,
# that goes through deskhat's gh shim, so it is the workspace account's token.
# TAP_DIR is a clone of gadfly666/homebrew-tap (default: ../homebrew-tap).
# --dry-run checks the tree and the version, then prints every step without
# running it.

set -euo pipefail

dry_run=0
if [ "${1:-}" = --dry-run ]; then
  dry_run=1
  shift
fi
die() { printf 'release: %s\n' "$*" >&2; exit 1; }
[ $# -eq 1 ] || die "usage: scripts/release.sh [--dry-run] vMAJOR.MINOR.PATCH"
tag=$1
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "the version must look like vMAJOR.MINOR.PATCH, such as v0.1.0, not '$tag'"

repo_url=https://github.com/gadfly666/deskhat
tarball="$repo_url/archive/refs/tags/$tag.tar.gz"

root=$(git rev-parse --show-toplevel)
cd "$root"
tap_dir=${TAP_DIR:-$(dirname "$root")/homebrew-tap}

# Checks, run in a dry run too: they change nothing.
[ -z "$(git status --porcelain)" ] || die "the tree has uncommitted changes; commit or stash them first"
branch=$(git symbolic-ref --short -q HEAD || true)
[ "$branch" = main ] || die "release from main, not '${branch:-a detached HEAD}'"
if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
  die "the tag $tag already exists"
fi
if git remote get-url origin >/dev/null 2>&1 && [ -n "$(git ls-remote --tags origin "refs/tags/$tag")" ]; then
  die "the tag $tag already exists on origin"
fi

# step prints a command, then runs it unless this is a dry run.
step() {
  printf '+ %s\n' "$*"
  [ "$dry_run" = 1 ] || "$@"
}
# note prints what a step does that isn't a single command.
note() { printf '+ # %s\n' "$*"; }

# pin rewrites file through a sed expression, in place, portably.
pin() {
  local file=$1 expr=$2
  note "pin $file to $tag"
  [ "$dry_run" = 1 ] && return
  sed -E "$expr" "$file" >"$file.tmp" && mv "$file.tmp" "$file"
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum | awk '{print $1}'; else shasum -a 256 | awk '{print $1}'; fi
}

echo "Releasing deskhat $tag$([ "$dry_run" = 1 ] && echo ' (dry run: nothing is run)')"

# 1. Tests.
step go test ./...

# 2. Pin, commit, tag, push.
pin install.sh 's/(DESKHAT_VERSION:-)v[0-9]+\.[0-9]+\.[0-9]+/\1'"$tag"'/'
pin README.md 's#(gadfly666/deskhat/)v[0-9]+\.[0-9]+\.[0-9]+(/install\.sh)#\1'"$tag"'\2#g'
step git add install.sh README.md
if [ "$dry_run" = 1 ] || ! git diff --cached --quiet; then
  step git commit -q -m "chore(release): $tag"
fi
step git tag -a "$tag" -m "deskhat $tag"
step git push origin main "$tag"

# 3. Linux binaries and checksums. The token never appears on a command line.
note "GITHUB_TOKEN=\$(gh auth token) goreleaser release --clean"
if [ "$dry_run" = 0 ]; then
  GITHUB_TOKEN=$(gh auth token) || die "gh auth token failed; run this in the owner's workspace"
  export GITHUB_TOKEN
  printf '+ goreleaser release --clean\n'
  goreleaser release --clean
  unset GITHUB_TOKEN
fi

# 4. Homebrew tap.
note "sha256 of $tarball"
sha=0000000000000000000000000000000000000000000000000000000000000000
if [ "$dry_run" = 0 ]; then
  sha=$(curl -fsSL "$tarball" | sha256)
fi
formula="$tap_dir/Formula/deskhat.rb"
step git -C "$tap_dir" pull -q --ff-only
note "write $formula from packaging/homebrew/deskhat.rb with url $tarball and its sha256"
if [ "$dry_run" = 0 ]; then
  mkdir -p "$(dirname "$formula")"
  sed -E -e 's#archive/refs/tags/v[0-9]+\.[0-9]+\.[0-9]+\.tar\.gz#archive/refs/tags/'"$tag"'.tar.gz#' \
    -e 's#^(  sha256 ")[0-9a-f]{64}(")#\1'"$sha"'\2#' packaging/homebrew/deskhat.rb >"$formula"
fi
step git -C "$tap_dir" add Formula/deskhat.rb
step git -C "$tap_dir" commit -q -m "chore(deskhat): update to $tag"
step git -C "$tap_dir" push -q

echo "Done: $repo_url/releases/tag/$tag"
