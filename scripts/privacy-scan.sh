#!/usr/bin/env bash
# Checks that nothing private is about to be published: greps the tracked
# tree (or a given commit) and, with --image, the binary inside an image,
# for patterns kept outside the repo, so the list itself is never public.
#
#   scripts/privacy-scan.sh [REV] [--image IMAGE]
#
# Patterns: one extended regex per line (case-insensitive, # comments) in
# $LLIBRO_PRIVATE_PATTERNS, default ~/.config/llibro/private-patterns.
# LICENSE may carry the copyright holder's name; nothing else may.
set -euo pipefail
cd "$(dirname "$0")/.."

patterns="${LLIBRO_PRIVATE_PATTERNS:-$HOME/.config/llibro/private-patterns}"
[ -r "$patterns" ] || { echo "no pattern file at $patterns" >&2; exit 2; }
rev=HEAD image=""
while [ $# -gt 0 ]; do
  case "$1" in
    --image) image="$2"; shift 2 ;;
    *) rev="$1"; shift ;;
  esac
done

git rev-parse --verify -q "$rev^{commit}" >/dev/null || { echo "no such commit: $rev" >&2; exit 2; }

list=$(mktemp)
trap 'rm -f "$list"' EXIT
grep -vE '^\s*(#|$)' "$patterns" >"$list"

found=0
# The tree: file contents, then file names.
if git grep -n -I -i -E -f "$list" "$rev" -- ':!LICENSE'; then found=1; fi
if git ls-tree -r --name-only "$rev" | grep -i -E -f "$list"; then found=1; fi
# LICENSE: everything but the copyright line.
if git show "$rev:LICENSE" | grep -v '^Copyright' | grep -n -i -E -f "$list"; then found=1; fi

if [ -n "$image" ]; then
  c=$(docker create "$image")
  if docker cp "$c:/llibro" - | strings | grep -i -E -f "$list" | head -20 | grep .; then found=1; fi
  docker rm "$c" >/dev/null
fi

if [ "$found" = 1 ]; then
  echo "privacy-scan: private details found (above)" >&2
  exit 1
fi
echo "privacy-scan: clean (${rev}${image:+, image $image})"
