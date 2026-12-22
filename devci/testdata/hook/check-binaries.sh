#!/usr/bin/env bash
# Fails when a repo would hold a build artifact: an executable or archive of any size, or any
# other binary file over 1 MB. A stray `go build` in a module folder writes an executable named
# after the folder, and `git add -A` picks it up. Once pushed, only a history rewrite removes it.
#
#   check-binaries.sh            every tracked file in the work tree (CI, `make check-binaries`)
#   check-binaries.sh --staged   files the next commit adds or changes (the pre-commit hook)
#   check-binaries.sh --push     files added by commits that no remote has yet (pre-push), with
#                                git's pre-push lines on stdin
#
# Detection is by content, not by name, so an executable without an extension is caught.
# Executables: ELF, Mach-O, universal/Java class, PE, wasm, ar. Archives: gzip, zip, xz, bzip2,
# zstd, 7z, rar, tar. Other files count as binary when their first 8000 bytes hold a NUL, as
# git decides. Text files of any size pass, so lockfiles and generated code are fine.
#
# A file that belongs in the repo gets a line in .gitattributes: `path/to/fixture.tgz allow-binary`.
# BINARY_MAX_BYTES changes the 1 MB limit. `git commit --no-verify` skips the hook once.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
max=${BINARY_MAX_BYTES:-1048576}
mode=${1:-tree}
case "$mode" in tree | --staged | --push) ;; *) echo "usage: $0 [--staged|--push]" >&2; exit 2 ;; esac

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
found=""

# classify <size> <path>: reads the file's first 8000 bytes from $tmp, prints a reason or nothing.
classify() {
  local size=$1 magic
  magic=$(od -An -tx1 -N8 "$tmp" | tr -d ' \n')
  case "$magic" in
    7f454c46* | cffaedfe* | cefaedfe* | feedfacf* | feedface* | cafebabe* | 0061736d* | 213c617263683e*) echo executable; return ;;
    4d5a*) echo "executable (PE)"; return ;;
    1f8b* | 504b0304* | fd377a585a00* | 425a68* | 28b52ffd* | 377abcaf271c* | 526172211a*) echo archive; return ;;
  esac
  [ "$(dd if="$tmp" bs=1 skip=257 count=5 2>/dev/null)" = ustar ] && { echo archive; return; }
  if [ "$size" -gt "$max" ] && [ "$(LC_ALL=C tr -d '\000' <"$tmp" | wc -c)" -lt "$(wc -c <"$tmp")" ]; then
    echo "binary, $((size / 1024)) KB"
  fi
}

allowed() { # allowed <path> [--cached]
  git check-attr ${2:+"$2"} allow-binary -- "$1" | grep -q ': allow-binary: set$'
}

flag() { found="$found  $1 ($2)"$'\n'; }

check_blob() { # check_blob <blob> <path> [--cached]
  local size reason
  size=$(git cat-file -s "$1")
  { git cat-file blob "$1" | head -c 8000 >"$tmp"; } 2>/dev/null || true
  reason=$(classify "$size")
  if [ -n "$reason" ] && ! allowed "$2" ${3:+"$3"}; then flag "$2" "$reason"; fi
}

case "$mode" in
  tree)
    # git marks a file -text when its first 8000 bytes hold a NUL. Every executable and archive
    # format above has one there, so only those files need a look.
    while IFS=$'\t' read -r -d '' eol f; do
      case "$eol" in i/-text*) ;; *) continue ;; esac
      [ -f "$f" ] && [ ! -L "$f" ] || continue
      size=$(wc -c <"$f" | tr -d ' ')
      head -c 8000 "$f" >"$tmp"
      reason=$(classify "$size")
      if [ -n "$reason" ] && ! allowed "$f"; then flag "$f" "$reason"; fi
    done < <(git ls-files --eol -z)
    ;;
  --staged)
    against=HEAD
    git rev-parse -q --verify HEAD >/dev/null || against=$(git hash-object -t tree /dev/null)
    # Added and modified only: deleting or renaming a tracked binary must stay possible.
    while IFS= read -r -d '' f; do
      blob=$(git rev-parse -q --verify ":$f") || continue
      [ "$(git ls-files -s -- "$f" | cut -c1-6)" = 120000 ] && continue
      check_blob "$blob" "$f" --cached
    done < <(git diff --cached --name-only --diff-filter=AM --no-renames -z "$against")
    ;;
  --push)
    zero=0000000000000000000000000000000000000000
    tips=""
    while read -r _ local_sha _ _; do
      if [ -n "$local_sha" ] && [ "$local_sha" != "$zero" ]; then tips="$tips $local_sha"; fi
    done
    [ -n "$tips" ] || exit 0
    seen=" "
    # Every blob the pushed commits add, not only the tip's tree: a binary added and then
    # deleted in the same push still lands in history.
    # shellcheck disable=SC2086
    while IFS=$'\t' read -r meta path; do
      set -- $meta
      if [ "$1" = :120000 ] || [ "$2" = 120000 ]; then continue; fi
      blob=$4
      case "$seen" in *" $blob "*) continue ;; esac
      seen="$seen$blob "
      check_blob "$blob" "$path"
    done < <(git log --format= --raw --no-abbrev --no-renames --diff-filter=AM $tips --not --remotes)
    ;;
esac

[ -z "$found" ] && exit 0
{
  echo "check-binaries: build artifacts would enter the repo:"
  printf '%s' "$found"
  echo
  echo "Executables and archives aren't allowed at any size, and other binary files only up to $((max / 1024)) KB."
  case "$mode" in
    tree) echo "Stop tracking one and keep the file: git rm --cached <file>" ;;
    --staged) echo "Unstage one: git restore --staged <file>" ;;
    --push) echo "Remove it from the commits being pushed (git rebase -i), or the blob stays in history." ;;
  esac
  echo "Ignore it: echo '/<name>' >> <dir>/.gitignore"
  echo "If it belongs in the repo, add '<path> allow-binary' to .gitattributes."
} >&2
exit 1
