#!/usr/bin/env bash
# Maintainer release script for Relay (Gitflow: feat|fix|refactor|hotfix/* -> dev -> release/vX.Y.Z -> main).
# Usage: scripts/release.sh <patch|minor|major>

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

die() { echo "error: $*" >&2; exit 1; }
step() { echo; echo "==> $*"; }

bump="${1:-}"
[[ "$bump" =~ ^(patch|minor|major)$ ]] || die "usage: scripts/release.sh <patch|minor|major>"

cd "$ROOT_DIR"

source_branch="$(git symbolic-ref --short HEAD)"
[[ "$source_branch" =~ ^(feature|feat|fix|refactor|hotfix)/ ]] \
  || die "current branch '$source_branch' is not feature/*, feat/*, fix/*, refactor/* or hotfix/*"
git diff --quiet && git diff --cached --quiet || die "working tree has uncommitted changes"

step "Fetching origin"
git fetch origin --prune --tags

latest_tag="$(git tag --list 'v[0-9]*.[0-9]*.[0-9]*' --sort=-v:refname | head -n 1)"
current="${latest_tag#v}"
current="${current:-0.0.0}"

IFS=. read -r major minor patch <<<"$current"
case "$bump" in
  major) version="$((major + 1)).0.0" ;;
  minor) version="$major.$((minor + 1)).0" ;;
  patch) version="$major.$minor.$((patch + 1))" ;;
esac
tag="v$version"
release_branch="release/$tag"

sync_branch() {
  local branch="$1" local_sha remote_sha
  remote_sha="$(git rev-parse "origin/$branch")"
  if ! local_sha="$(git rev-parse -q --verify "refs/heads/$branch")"; then
    git branch "$branch" "origin/$branch"
  elif [[ "$local_sha" != "$remote_sha" ]]; then
    git merge-base --is-ancestor "$local_sha" "$remote_sha" \
      || die "local $branch has commits not on origin/$branch; reconcile it first"
    git branch -f "$branch" "origin/$branch"
  fi
}

step "Syncing dev and main with origin"
sync_branch dev
sync_branch main

echo "Releasing $source_branch: $current -> $version"

step "Pushing $source_branch"
git push --force-with-lease -u origin "$source_branch"

step "Merging $source_branch into dev"
git checkout dev
git merge --no-ff "$source_branch" -m "Merge branch '$source_branch' into dev"
git push origin dev

step "Creating $release_branch"
git checkout -b "$release_branch"
git push -u origin "$release_branch"

step "Merging $release_branch into main and tagging $tag"
git checkout main
git merge --no-ff "$release_branch" -m "Merge branch '$release_branch' into main"
git tag -a "$tag" -m "Release $version"
git push --atomic origin main "refs/tags/$tag"

step "Back-merging main into dev"
git checkout dev
git merge --no-ff main -m "Merge branch 'main' into dev"
git push origin dev

step "Deleting $release_branch and $source_branch"
git branch -d "$release_branch" "$source_branch"
git push origin --delete "$release_branch" "$source_branch"

echo
echo "Released $tag — GitHub Actions will build and publish the release binaries."
