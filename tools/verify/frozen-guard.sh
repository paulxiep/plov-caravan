#!/bin/sh
# The earlier compiler is as it was at one commit: every path, mode and content under internal/compiler/ and the
# file cmd/caravan/up.go, with nothing added and nothing deleted. Its tests and their golden files are what the new
# compiler is compared with, so an edit there would let the two change together unseen.
#
# Usage: sh tools/verify/frozen-guard.sh <checkout> <workspace>
#   checkout   the repository with its Git metadata; only read, so it may be mounted read-only
#   workspace  the copy of the repository that the other steps build and test; only read
#
# Three comparisons with the base commit, which must be an ancestor of the checkout's HEAD, and all must hold:
#   in Git      What a commit made now would hold: the paths, modes and blobs of the checkout's index, and as additions
#               the files under the two places that are neither tracked nor ignored. It shows a changed mode, which a
#               Windows working tree cannot. It does not show an edit that is not staged.
#   attributes  The attributes that decide a compared file's line endings, `text` (which `binary` unsets), `eol` and the
#               older `crlf`: those Git gives it now, by the checkout's files and by its index, are those the base
#               commit's .gitattributes gave it. No later rule and no local setting can pin or unpin one.
#   on disk     The files of the workspace, byte for byte with the base commit's blobs. It shows that the tests ran on
#               the base commit's bytes, staged or not. It does not compare modes.
#
# One difference on disk is allowed: a file to which the base commit gave none of those attributes may equal its blob
# with every line feed written as CR LF, which is what a Windows checkout makes of it. A file with one of them must
# equal its blob, and a file in which only some lines end in CR LF fails.
#
# It prints a line for each difference. A checkout without Git metadata, or whose history lacks the base commit (a
# shallow clone), fails: the check is never skipped. It needs no network.
set -eu

SRC="${1:?usage: frozen-guard.sh <checkout> <workspace>}"
WS="${2:?usage: frozen-guard.sh <checkout> <workspace>}"
BASE=31ee8f64147748f64d6f1a92c15fe566299e0a9d
SHORT=31ee8f6
CR="$(printf '\r')"

fail() { echo "FAIL: $*" >&2; exit 1; }

test -d "$SRC" || fail "no directory $SRC"
test -d "$WS" || fail "no directory $WS"
SRC="$(CDPATH= cd -- "$SRC" && pwd -P)"
WS="$(CDPATH= cd -- "$WS" && pwd -P)"

# Nothing Git is asked here writes: no command refreshes the index, and the optional locks are off. Replacement
# objects are not followed, so that the base commit's blobs are its own.
export GIT_OPTIONAL_LOCKS=0 GIT_NO_REPLACE_OBJECTS=1 LC_ALL=C
repo() { git -c safe.directory="$SRC" -c core.quotePath=false -C "$SRC" "$@"; }

if [ ! -e "$SRC/.git" ] || ! repo rev-parse --git-dir > /dev/null; then
  fail "no Git metadata in $SRC, so the earlier compiler cannot be compared with $SHORT"
fi
if ! repo cat-file -e "$BASE^{commit}" 2> /dev/null; then
  fail "commit $BASE is not in the history of $SRC (a shallow clone?), so the earlier compiler cannot be compared with it"
fi

status=0
repo merge-base --is-ancestor "$BASE" HEAD || status=$?
case "$status" in
  0) ;;
  1) fail "commit $BASE is in $SRC but is not an ancestor of its HEAD, so the earlier compiler cannot be compared with it" ;;
  *) fail "Git could not say whether commit $BASE is an ancestor of the HEAD of $SRC" ;;
esac

T="$(mktemp -d)"
trap 'rm -r "$T"' EXIT
: > "$T/differences"

differ() { printf '%s: %s: %s\n' "$1" "$2" "$3" >> "$T/differences"; }

# The base commit's files, one per line: mode, blob, a tab, path.
repo ls-tree -r "$BASE" -- internal/compiler cmd/caravan/up.go > "$T/tree"
sed 's/^\([0-9]*\) [a-z]* /\1 /' "$T/tree" > "$T/base"
cut -f2 "$T/base" | sort > "$T/base.paths"
grep -q '^internal/compiler/' "$T/base.paths" || fail "$SHORT holds no file under internal/compiler/"
grep -qxF cmd/caravan/up.go "$T/base.paths" || fail "$SHORT holds no cmd/caravan/up.go"

# In Git. An index line is mode, blob, stage, a tab, path; an unmerged path has lines at other stages than 0, none
# of which a commit could hold.
repo ls-files -s -- internal/compiler cmd/caravan/up.go > "$T/index"
repo ls-files --others --exclude-standard -- internal/compiler cmd/caravan/up.go > "$T/untracked"
awk -F '\t' '
  { split($1, f, " ") }
  FILENAME == ARGV[1] { mode[$2] = f[1]; blob[$2] = f[2]; next }
  FILENAME == ARGV[2] {
    if (f[3] != 0) { if (!($2 in seen)) print "in Git: unmerged: " $2; seen[$2] = 1; next }
    seen[$2] = 1
    if (!($2 in mode)) { print "in Git: added: " $2; next }
    if (f[1] != mode[$2]) print "in Git: mode changed: " $2
    if (f[2] != blob[$2]) print "in Git: content changed: " $2
    next
  }
  # A path of the base commit that is no longer tracked is a deletion, whatever lies on disk.
  !($0 in mode) { print "in Git: added: " $0 }
  END { for (p in mode) if (!(p in seen)) print "in Git: deleted: " p }
' "$T/base" "$T/index" "$T/untracked" > "$T/git"
sort "$T/git" >> "$T/differences"

# Attributes. This Git cannot be asked for a path's attributes at a commit, so the base commit's are read in an empty
# repository made here, which borrows the checkout's objects and whose index is the base commit's tree. `--cached`
# reads .gitattributes from that index alone; the repository has no attributes file of its own, and the user's and
# the system's are left out.
git init -q --template= "$T/repo"
repo rev-parse --path-format=absolute --git-path objects > "$T/repo/.git/objects/info/alternates"
git -C "$T/repo" read-tree "$BASE"
GIT_ATTR_NOSYSTEM=1 git -c core.attributesFile=/dev/null -c core.quotePath=false -C "$T/repo" \
  check-attr --cached --stdin text eol crlf < "$T/base.paths" > "$T/attributes.base"
repo check-attr --stdin text eol crlf < "$T/base.paths" > "$T/attributes.files"
repo check-attr --cached --stdin text eol crlf < "$T/base.paths" > "$T/attributes.index"
# Three lines a path in each: path, attribute and value, with `: ` between them.
for attributes in "$T/attributes.base" "$T/attributes.files" "$T/attributes.index"; do
  test "$(wc -l < "$attributes")" -eq "$((3 * $(wc -l < "$T/base.paths")))" || fail "Git did not give every attribute asked for"
done
for now in files index; do
  awk 'NR == FNR { was[FNR] = $0; next } $0 != was[FNR] { sub(/: [a-z]+: [^ ]*$/, ""); print }' \
    "$T/attributes.base" "$T/attributes.$now"
done | sort -u > "$T/attributes.changed"
sed 's/^/attributes changed: /' "$T/attributes.changed" >> "$T/differences"
sed -n 's/: text: unspecified$//p' "$T/attributes.base" > "$T/no.text"
sed -n 's/: eol: unspecified$//p' "$T/attributes.base" > "$T/no.eol"
sed -n 's/: crlf: unspecified$//p' "$T/attributes.base" > "$T/no.crlf"
sort "$T/no.text" "$T/no.eol" "$T/no.crlf" | uniq -c | sed -n 's/^ *3 //p' > "$T/unpinned"

# unpinned <path>: the base commit gave the path none of the three attributes.
unpinned() { grep -qxF -- "$1" "$T/unpinned"; }

# with_crlf <file>: the file with every line feed written as CR LF; a last line without one stays without.
with_crlf() {
  if [ "$(tail -c 1 "$1" | wc -l)" -eq 1 ]; then sed "s/\$/$CR/" "$1"; else sed "\$!s/\$/$CR/" "$1"; fi
}

# On disk.
while IFS="$(printf '\t')" read -r entry path; do
  file="$WS/$path"
  if [ ! -e "$file" ] && [ ! -L "$file" ]; then
    differ "on disk" deleted "$path"
    continue
  fi
  if [ -L "$file" ] || [ ! -f "$file" ]; then
    differ "on disk" "not a regular file" "$path"
    continue
  fi
  repo cat-file blob "${entry#* }" > "$T/blob"
  if cmp -s "$T/blob" "$file"; then continue; fi
  with_crlf "$T/blob" > "$T/blob.crlf"
  if cmp -s "$T/blob.crlf" "$file" && unpinned "$path"; then continue; fi
  tr -d '\r' < "$T/blob" > "$T/blob.bare"
  tr -d '\r' < "$file" > "$T/file.bare"
  if cmp -s "$T/blob.bare" "$T/file.bare"; then
    differ "on disk" "carriage returns changed" "$path"
  else
    differ "on disk" "content changed" "$path"
  fi
done < "$T/base"

for place in internal/compiler cmd/caravan/up.go; do
  if [ -e "$WS/$place" ] || [ -L "$WS/$place" ]; then
    (cd "$WS" && find "$place" ! -type d)
  fi
done > "$T/disk"
sort "$T/disk" > "$T/disk.paths"
comm -13 "$T/base.paths" "$T/disk.paths" > "$T/disk.added"
while IFS= read -r path; do
  differ "on disk" added "$path"
done < "$T/disk.added"

if [ -s "$T/differences" ]; then
  cat "$T/differences"
  fail "the earlier compiler is not as it was at $SHORT: $(($(wc -l < "$T/differences"))) difference(s)"
fi
echo "OK: the earlier compiler is as it was at $SHORT: $(($(wc -l < "$T/base"))) files, paths, modes and contents"
