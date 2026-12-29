#!/usr/bin/env bash
# Releases deskhat. Run it from a clean main branch:
#
#   scripts/release.sh [--dry-run] vMAJOR.MINOR.PATCH
#
# Steps:
#   1. Run the tests.
#   2. Pin install.sh and the README's install line to the new tag, commit,
#      tag, and push.
#   3. Build and publish the Linux and macOS binaries and checksums with
#      GoReleaser.
#   4. Write the Homebrew tap's cask for the macOS binaries, with their
#      checksums from the published checksums file.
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
version=${tag#v}
checksums_url="$repo_url/releases/download/$tag/deskhat_${version}_checksums.txt"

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

# 3. Binaries and checksums. The token never appears on a command line.
note "GITHUB_TOKEN=\$(gh auth token) goreleaser release --clean"
if [ "$dry_run" = 0 ]; then
  GITHUB_TOKEN=$(gh auth token) || die "gh auth token failed; run this in the owner's workspace"
  export GITHUB_TOKEN
  printf '+ goreleaser release --clean\n'
  goreleaser release --clean
  unset GITHUB_TOKEN
fi

# 4. Homebrew tap: the cask installs the prebuilt macOS binaries.
note "read the macOS binaries' sha256 from $checksums_url"
arm_sha=0000000000000000000000000000000000000000000000000000000000000000
intel_sha=$arm_sha
if [ "$dry_run" = 0 ]; then
  sums=$(curl -fsSL "$checksums_url") || die "could not download $checksums_url"
  sum_of() {
    local s
    s=$(printf '%s\n' "$sums" | awk -v f="deskhat_${version}_$1" '$2 == f {print $1}')
    [[ $s =~ ^[0-9a-f]{64}$ ]] || die "no sha256 for deskhat_${version}_$1 in $checksums_url"
    printf '%s' "$s"
  }
  arm_sha=$(sum_of darwin_arm64)
  intel_sha=$(sum_of darwin_amd64)
fi
cask="$tap_dir/Casks/deskhat.rb"
step git -C "$tap_dir" pull -q --ff-only
note "write $cask from packaging/homebrew/deskhat.rb with version $version and the macOS sha256s"
if [ "$dry_run" = 0 ]; then
  mkdir -p "$(dirname "$cask")"
  sed -E -e 's#^(  version ")[^"]*(")#\1'"$version"'\2#' \
    -e 's#(arm: +")[0-9a-f]{64}(")#\1'"$arm_sha"'\2#' \
    -e 's#(intel: ")[0-9a-f]{64}(")#\1'"$intel_sha"'\2#' packaging/homebrew/deskhat.rb >"$cask"
fi
step git -C "$tap_dir" add Casks/deskhat.rb
# The formula built from source and needed an up-to-date Xcode; the cask
# replaces it.
if [ "$dry_run" = 1 ] || [ -e "$tap_dir/Formula/deskhat.rb" ]; then
  step git -C "$tap_dir" rm -q Formula/deskhat.rb
fi
step git -C "$tap_dir" commit -q -m "chore(deskhat): update to $tag"
step git -C "$tap_dir" push -q

echo "Done: $repo_url/releases/tag/$tag"
