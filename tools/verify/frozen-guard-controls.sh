#!/bin/sh
# Controls for tools/verify/frozen-guard.sh. Each makes one change in disposable copies, runs the guard on them, and
# requires the whole of what the guard prints: the lines for that change and no other. The checkout and the workspace
# given are never edited.
#
# Usage: sh tools/verify/frozen-guard-controls.sh <checkout> <workspace>
#
# A control's copy of the checkout holds its index and history, its .gitattributes, internal/compiler/ and
# cmd/caravan/up.go, and its copy of the workspace holds the last two: all that the guard reads. Copies of the files as
# they are must pass unchanged first.
#
# The controls do not depend on how the checkout stores its index or its working files. They read the index as a list
# of modes, blobs and paths, never as files of .git; a copy made from a checkout with a split index must pass too. All
# but the seventh run twice, on files that Git writes from that index: once with every file in LF, and once as a
# Windows checkout has them, the files no rule pins in CR LF and the pinned ones in LF. What a control stages is a blob
# it names itself, so that Git never reads a working file, and its line endings, for a change of something else.
#
#   1. The first byte of internal/compiler/lex.go is changed: not staged, the comparison on disk alone names it;
#      staged as well, both do; staged with the workspace left as it was, the comparison in Git alone does.
#   2. internal/compiler/zzcontrol.go is added, untracked: both comparisons name it.
#   3. internal/compiler/lex.go is made executable in the index: the comparison in Git names its mode.
#   4. One carriage return is put into internal/compiler/testdata/dev-bootstrap.override.golden.yaml, which
#      .gitattributes pins to LF: the comparison on disk names it. So it does with every line in CR LF.
#   5. internal/compiler/kinds.go is deleted: both comparisons name it.
#   6. The first byte of cmd/caravan/up.go is changed and staged: both comparisons name it.
#   7. The checkout is a clone of depth 1, whose history lacks the base commit: the guard fails saying so. It also
#      fails on a checkout with no Git metadata. HEAD is a commit with no parent, with the base commit still among the
#      objects: it fails saying that the commit is not an ancestor. HEAD is a merge whose second parent leads to the
#      base commit, as a hosted run checks out a pull request: it passes.
#   8. The two old definitions, internal/compiler/testdata/invoice-parse-bootstrap.yaml and invoice-parse-two-seams.yaml,
#      which no rule pins, are in CR LF throughout: the guard passes. With one line of the first in LF, it fails.
#   9. The attributes of the golden file of control 4 are changed in four ways: its rule taken out of the root
#      .gitattributes, not staged; the same staged, with the working file left as it was; an internal/.gitattributes
#      that unpins it; a line in .git/info/attributes that does. A fifth change pins the first definition of control 8.
#      The guard names the file each time. With the golden's rule gone and the golden in CR LF throughout, the
#      comparison on disk still names it too.
#
# It needs no network.
set -eu

SRC="${1:?usage: frozen-guard-controls.sh <checkout> <workspace>}"
WS="${2:?usage: frozen-guard-controls.sh <checkout> <workspace>}"
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)"
CR="$(printf '\r')"
BASE=31ee8f64147748f64d6f1a92c15fe566299e0a9d
SOURCE=internal/compiler/lex.go
DELETED=internal/compiler/kinds.go
COMMAND=cmd/caravan/up.go
GOLDEN=internal/compiler/testdata/dev-bootstrap.override.golden.yaml
DEFINITION=internal/compiler/testdata/invoice-parse-bootstrap.yaml
DEFINITION2=internal/compiler/testdata/invoice-parse-two-seams.yaml
OK_LINE='^OK: the earlier compiler is as it was at 31ee8f6: [1-9][0-9]* files, paths, modes and contents$'

fail() { echo "FAIL: $*" >&2; exit 1; }

test -d "$SRC" || fail "no directory $SRC"
SRC="$(CDPATH= cd -- "$SRC" && pwd -P)"
T="$(mktemp -d)"

# places <from> <to>: the two places the guard compares.
places() {
  mkdir -p "$2/internal" "$2/cmd/caravan"
  cp -R "$1/internal/compiler" "$2/internal/compiler"
  cp "$1/$COMMAND" "$2/$COMMAND"
}

# take <checkout> <workspace> <name>: copies at $T/<name>/checkout and $T/<name>/workspace. The copy of the checkout is
# a repository of its own, with the checkout's index entries and its HEAD commit. Of the checkout's thousands of objects
# it holds the few that the guard and the controls read, packed: it borrows the checkout's objects, which Git only
# reads there, until they are packed and no longer, since reading a mounted checkout in every run would take minutes.
# Its files are those the guard reads: an ignored one is left out, as the guard does.
take() {
  from="$1" to="$T/$3/checkout"
  mkdir -p "$to" "$T/$3/workspace"
  git -c init.defaultBranch=main init -q --template= "$to"
  git -c safe.directory="$from" -C "$from" rev-parse --path-format=absolute --git-path objects \
    > "$to/.git/objects/info/alternates" || fail "no Git metadata in $from to copy"
  git -c safe.directory="$from" -C "$from" ls-files --stage -z > "$T/$3.entries"
  git -C "$to" update-index -z --index-info < "$T/$3.entries"
  head="$(git -c safe.directory="$from" -C "$from" rev-parse --verify 'HEAD^{commit}')"
  # Where a clone of limited depth ends its history; the base commit may still be within it.
  limit="$(git -c safe.directory="$from" -C "$from" rev-parse --path-format=absolute --git-path shallow)"
  if [ -s "$limit" ]; then cp "$limit" "$to/.git/shallow"; fi
  git -C "$to" update-ref HEAD "$head"
  # The history's commits, the base commit's directories, and the compared files' blobs there and in the index. Without
  # the base commit there is nothing to pack, and the guard says what is wrong.
  if git -C "$to" cat-file -e "$BASE^{commit}" 2> /dev/null; then
    git -C "$to" rev-list "$head" > "$T/$3.commits"
    git -C "$to" ls-tree -r -t "$BASE" > "$T/$3.tree"
    git -C "$to" ls-files -s -- .gitattributes internal/compiler "$COMMAND" > "$T/$3.staged"
    {
      cat "$T/$3.commits"
      git -C "$to" rev-parse "$BASE^{tree}"
      awk -F '\t' '{ split($1, f, " ") }
        f[2] == "tree" || $2 == ".gitattributes" || $2 == "'"$COMMAND"'" || $2 ~ /^internal\/compiler\// { print f[3] }' \
        "$T/$3.tree"
      cut -d ' ' -f 2 "$T/$3.staged"
    } | sort -u > "$T/$3.objects"
    git -C "$to" pack-objects -q "$to/.git/objects/pack/pack" < "$T/$3.objects" > /dev/null
    rm "${to:?}/.git/objects/info/alternates"
  fi
  git -c safe.directory="$from" -C "$from" ls-files -z --cached --others --exclude-standard -- .gitattributes \
    internal/.gitattributes cmd/.gitattributes cmd/caravan/.gitattributes internal/compiler "$COMMAND" > "$T/$3.files"
  tar -C "$from" --null -T "$T/$3.files" -cf "$T/$3.tar"
  tar -C "$to" -xf "$T/$3.tar"
  places "$2" "$T/$3/workspace"
}
take "$SRC" "$WS" given

# From here on Git reads no settings or attributes of the user or the system, only those of the copies.
mkdir "$T/home"
export HOME="$T/home" GIT_CONFIG_NOSYSTEM=1 GIT_ATTR_NOSYSTEM=1
unset XDG_CONFIG_HOME GIT_CONFIG_GLOBAL

# write_files <form> <core.autocrlf>: copies at $T/<form> whose files Git writes from the index with that setting. The
# setting is for this command alone.
write_files() {
  mkdir -p "$T/$1/checkout" "$T/$1/workspace"
  cp -R "$T/given/checkout/.git" "$T/$1/checkout/.git"
  git -C "$T/$1/checkout" ls-files -z -- .gitattributes internal/compiler "$COMMAND" > "$T/$1.files"
  git -C "$T/$1/checkout" -c core.autocrlf="$2" -c core.eol=lf checkout-index -q -z --stdin < "$T/$1.files"
  places "$T/$1/checkout" "$T/$1/workspace"
}

# endings <file>: `lf` with no carriage return, `crlf` with every line in CR LF, else `mixed`.
endings() {
  test -s "$1" || fail "no file $1"
  if [ "$(tr -cd '\r' < "$1" | wc -c)" -eq 0 ]; then
    echo lf
  elif [ "$(grep -c "$CR\$" "$1")" -eq "$(wc -l < "$1")" ]; then
    echo crlf
  else
    echo mixed
  fi
}

# copy <form> <name>: new copies at $T/<name>/checkout and $T/<name>/workspace, of the files in that form.
copy() { cp -R "$T/$1" "$T/$2"; }

# guard <name> <log>: the guard on the copies, its output kept; its exit status is returned.
guard() {
  sh "$HERE/frozen-guard.sh" "$T/$1/checkout" "$T/$1/workspace" > "$T/$2.log" 2>&1
}

# passes <name> <log>
passes() {
  guard "$1" "$2" || { cat "$T/$2.log" >&2; fail "control $2: the guard failed"; }
  if ! grep -q "$OK_LINE" "$T/$2.log" || [ "$(wc -l < "$T/$2.log")" -ne 1 ]; then
    cat "$T/$2.log" >&2
    fail "control $2: the guard did not print its OK line alone"
  fi
}

# fails_with <name> <log> <line>...: the guard fails, and prints these lines and nothing else.
fails_with() {
  name="$1" log="$2"
  shift 2
  if guard "$name" "$log"; then
    cat "$T/$log.log" >&2
    fail "control $log: the guard passed"
  fi
  printf '%s\n' "$@" > "$T/$log.want"
  if ! cmp -s "$T/$log.want" "$T/$log.log"; then
    echo "expected:" >&2
    cat "$T/$log.want" >&2
    echo "got:" >&2
    cat "$T/$log.log" >&2
    fail "control $log: the guard did not print what this change must give"
  fi
  sed 's/^/  /' "$T/$log.log"
}

# differs_with <name> <log> <line>...: as fails_with, with the guard's last line for that many differences added.
differs_with() {
  name="$1" log="$2"
  shift 2
  fails_with "$name" "$log" "$@" "FAIL: the earlier compiler is not as it was at 31ee8f6: $# difference(s)"
}

# change_byte <file>: its first byte becomes `~`, and nothing else changes.
change_byte() {
  test -s "$1" || fail "no file $1 to change"
  cp "$1" "$T/before"
  printf '~' | dd of="$1" bs=1 count=1 conv=notrunc 2> /dev/null
  test "$(cmp -l "$T/before" "$1" | wc -l)" -eq 1 || fail "the change to $1 did not take"
}

# to_crlf <file>: every line ends in CR LF, whatever it ended in before.
to_crlf() {
  test -s "$1" || fail "no file $1 to change"
  tr -d '\r' < "$1" | sed "s/\$/$CR/" > "$T/crlf.new"
  cp "$T/crlf.new" "$1"
  test "$(endings "$1")" = crlf || fail "$1 is not in CR LF throughout"
}

# setting <checkout> <path>: the path's text and eol settings, on one line.
setting() {
  git -C "$1" check-attr text eol -- "$2" | sed 's/^.*: //' | tr '\n' ' '
}

# entry <checkout> <path>: the path's mode and blob in the index.
entry() {
  git -C "$1" ls-files -s -- "$2" | cut -d ' ' -f 1,2
}

# stage <checkout> <mode> <blob> <path>: that mode and blob for the path in the index; no working file is read.
stage() {
  git -C "$1" update-index --cacheinfo "$2,$3,$4"
  test "$(entry "$1" "$4")" = "$2 $3" || fail "staging $4 did not take"
}

# stage_file <checkout> <path> <file>: the bytes of the file, as they are, for the path in the index, its mode kept.
stage_file() {
  mode="$(entry "$1" "$2" | cut -d ' ' -f 1)"
  stage "$1" "$mode" "$(git -C "$1" hash-object -w --no-filters "$3")" "$2"
}

# stage_byte <checkout> <path>: the path's blob in the index with its first byte changed, its mode kept.
stage_byte() {
  git -C "$1" cat-file blob ":$2" > "$T/staged"
  change_byte "$T/staged"
  stage_file "$1" "$2" "$T/staged"
}

# commit_tree <checkout> <argument>...: a commit made of a tree, with no working file read; its hash is printed.
commit_tree() {
  repository="$1"
  shift
  git -C "$repository" -c user.name=control -c user.email=control@example.invalid commit-tree -m control "$@"
}

# small_tree <checkout>: a tree of the compared files alone, made of the index entries; its hash is printed.
small_tree() {
  git -C "$1" ls-files -s -- .gitattributes internal/compiler "$COMMAND" > "$T/small.entries"
  GIT_INDEX_FILE="$T/small.index" git -C "$1" update-index --index-info < "$T/small.entries"
  GIT_INDEX_FILE="$T/small.index" git -C "$1" write-tree
}

passes given given
echo "OK: the copies pass unchanged, the files as they are"

write_files lf false
write_files crlf true
for path in "$SOURCE" "$DELETED" "$COMMAND" "$DEFINITION" "$DEFINITION2" "$GOLDEN"; do
  if [ "$path" = "$GOLDEN" ]; then want=lf; else want=crlf; fi
  test "$(endings "$T/lf/workspace/$path")" = lf || fail "$path is not in LF where every file must be"
  test "$(endings "$T/crlf/workspace/$path")" = "$want" || fail "$path is not in $want as a Windows checkout has it"
done

copy lf split
git -C "$T/split/checkout" update-index --split-index
ls "$T/split/checkout/.git" | grep -q '^sharedindex\.' || fail "the index to copy was not split"
take "$T/split/checkout" "$T/split/workspace" joined
passes joined joined
echo "OK: the copies pass unchanged, made from a checkout with a split index"

# controls <form> <words>: the controls but the seventh, on the files in that form.
controls() {
  form="$1" words="$2"

  passes "$form" "$form"
  echo "OK: the copies pass unchanged, $words"

  # 1. One byte of a source file, seen by each comparison alone and by both.
  copy "$form" "$form-content"
  change_byte "$T/$form-content/checkout/$SOURCE"
  change_byte "$T/$form-content/workspace/$SOURCE"
  differs_with "$form-content" "$form-content-unstaged" "on disk: content changed: $SOURCE"
  stage_byte "$T/$form-content/checkout" "$SOURCE"
  differs_with "$form-content" "$form-content-staged" \
    "in Git: content changed: $SOURCE" "on disk: content changed: $SOURCE"
  cp "$T/$form/workspace/$SOURCE" "$T/$form-content/workspace/$SOURCE"
  differs_with "$form-content" "$form-content-git" "in Git: content changed: $SOURCE"
  echo "OK: control 1, one byte of a source file changed, fails on disk unstaged, in both staged, and in Git alone; $words"

  # 2. A file added.
  copy "$form" "$form-added"
  for side in checkout workspace; do
    ADDED="$T/$form-added/$side/internal/compiler/zzcontrol.go"
    test ! -e "$ADDED" || fail "control added: the file to add is already there"
    printf 'package compiler\n' > "$ADDED"
  done
  differs_with "$form-added" "$form-added" \
    "in Git: added: internal/compiler/zzcontrol.go" "on disk: added: internal/compiler/zzcontrol.go"
  echo "OK: control 2, an untracked file added, fails in both comparisons; $words"

  # 3. A mode changed in the index, the blob kept.
  copy "$form" "$form-mode"
  old="$(entry "$T/$form-mode/checkout" "$SOURCE")"
  test "${old% *}" = 100644 || fail "control mode: $SOURCE is not of mode 100644 before the change"
  stage "$T/$form-mode/checkout" 100755 "${old#* }" "$SOURCE"
  differs_with "$form-mode" "$form-mode" "in Git: mode changed: $SOURCE"
  echo "OK: control 3, a mode changed in the index, fails in Git; $words"

  # 4. Carriage returns in a golden file pinned to LF: one, then one on every line.
  copy "$form" "$form-golden"
  test "$(setting "$T/$form-golden/checkout" "$GOLDEN")" = "set lf " || fail "control golden: no rule pins $GOLDEN to LF"
  G="$T/$form-golden/workspace/$GOLDEN"
  test "$(endings "$G")" = lf || fail "control golden: $GOLDEN already holds a carriage return"
  sed "1s/\$/$CR/" "$G" > "$T/golden.new" && cp "$T/golden.new" "$G"
  test "$(grep -c "$CR\$" "$G")" -eq 1 || fail "control golden: the change did not take"
  differs_with "$form-golden" "$form-golden-one" "on disk: carriage returns changed: $GOLDEN"
  to_crlf "$G"
  differs_with "$form-golden" "$form-golden-all" "on disk: carriage returns changed: $GOLDEN"
  echo "OK: control 4, a golden file pinned to LF with one carriage return, or one on every line, fails on disk; $words"

  # 5. A file deleted.
  copy "$form" "$form-deleted"
  git -C "$T/$form-deleted/checkout" update-index --force-remove -- "$DELETED"
  test -z "$(entry "$T/$form-deleted/checkout" "$DELETED")" || fail "control deleted: the deletion did not take"
  rm "${T:?}/${form:?}-deleted/checkout/${DELETED:?}"
  rm "${T:?}/${form:?}-deleted/workspace/${DELETED:?}"
  differs_with "$form-deleted" "$form-deleted" "in Git: deleted: $DELETED" "on disk: deleted: $DELETED"
  echo "OK: control 5, a file deleted, fails in both comparisons; $words"

  # 6. The second place.
  copy "$form" "$form-command"
  change_byte "$T/$form-command/checkout/$COMMAND"
  change_byte "$T/$form-command/workspace/$COMMAND"
  stage_byte "$T/$form-command/checkout" "$COMMAND"
  differs_with "$form-command" "$form-command" \
    "in Git: content changed: $COMMAND" "on disk: content changed: $COMMAND"
  echo "OK: control 6, one byte of $COMMAND changed, fails in both comparisons; $words"

  # 8. The old definitions as a Windows checkout writes them, then one line of one of them in LF.
  copy "$form" "$form-definitions"
  for path in "$DEFINITION" "$DEFINITION2"; do
    test "$(setting "$T/$form-definitions/checkout" "$path")" = "unspecified unspecified " \
      || fail "control definitions: a rule pins $path"
    to_crlf "$T/$form-definitions/workspace/$path"
  done
  passes "$form-definitions" "$form-definitions"
  D="$T/$form-definitions/workspace/$DEFINITION"
  sed "1s/$CR\$//" "$D" > "$T/definition.new" && cp "$T/definition.new" "$D"
  test "$(grep -c "$CR\$" "$D")" -eq "$(($(wc -l < "$D") - 1))" || fail "control definitions: the change did not take"
  differs_with "$form-definitions" "$form-definitions-mixed" "on disk: carriage returns changed: $DEFINITION"
  echo "OK: control 8, the two old definitions in CR LF throughout, pass; with one line in LF, fail; $words"

  # 9. Attributes changed: each way a later rule or a local setting can unpin the golden file, and one that pins a
  # file.
  copy "$form" "$form-attributes"
  A="$T/$form-attributes/checkout"
  test "$(grep -c '^\*\.golden\.yaml ' "$A/.gitattributes")" -eq 1 \
    || fail "control attributes: the golden's rule is not there exactly once"
  sed '/^\*\.golden\.yaml /d' "$A/.gitattributes" > "$T/attributes.new"
  cp "$T/attributes.new" "$A/.gitattributes"
  test "$(setting "$A" "$GOLDEN")" = "unspecified unspecified " \
    || fail "control attributes: the rule taken out did not unpin the golden"
  differs_with "$form-attributes" "$form-attributes-rule" "attributes changed: $GOLDEN"
  to_crlf "$T/$form-attributes/workspace/$GOLDEN"
  differs_with "$form-attributes" "$form-attributes-crlf" \
    "attributes changed: $GOLDEN" "on disk: carriage returns changed: $GOLDEN"
  cp "$T/$form/workspace/$GOLDEN" "$T/$form-attributes/workspace/$GOLDEN"
  git -C "$A" cat-file blob :.gitattributes | sed '/^\*\.golden\.yaml /d' > "$T/rules"
  stage_file "$A" .gitattributes "$T/rules"
  cp "$T/$form/checkout/.gitattributes" "$A/.gitattributes"
  test "$(setting "$A" "$GOLDEN")" = "set lf " \
    || fail "control attributes: the working file does not pin the golden again"
  differs_with "$form-attributes" "$form-attributes-staged" "attributes changed: $GOLDEN"

  copy "$form" "$form-nested"
  A="$T/$form-nested/checkout"
  test ! -e "$A/internal/.gitattributes" || fail "control nested: internal/.gitattributes is already there"
  printf '*.golden.yaml !text !eol\n' > "$A/internal/.gitattributes"
  test "$(setting "$A" "$GOLDEN")" = "unspecified unspecified " || fail "control nested: the golden is still pinned"
  differs_with "$form-nested" "$form-nested" "attributes changed: $GOLDEN"

  copy "$form" "$form-local"
  A="$T/$form-local/checkout"
  mkdir -p "$A/.git/info"
  printf '*.golden.yaml !text !eol\n' > "$A/.git/info/attributes"
  test "$(setting "$A" "$GOLDEN")" = "unspecified unspecified " || fail "control local: the golden is still pinned"
  differs_with "$form-local" "$form-local" "attributes changed: $GOLDEN"

  copy "$form" "$form-pinned"
  A="$T/$form-pinned/checkout"
  printf '/%s text eol=lf\n' "$DEFINITION" >> "$A/.gitattributes"
  test "$(setting "$A" "$DEFINITION")" = "set lf " || fail "control pinned: the rule added does not pin $DEFINITION"
  differs_with "$form-pinned" "$form-pinned" "attributes changed: $DEFINITION"
  echo "OK: control 9, a golden file unpinned by a rule taken out, a nested file or a local setting, or a definition pinned, fails; $words"
}
controls lf "every file in LF"
controls crlf "the files as a Windows checkout has them"

# 7. A history without the base commit, and no history. The copy first gets a commit of the compared files alone on
# top of the checkout's history, so that the clone moves few objects; with that history the guard passes, and the
# clone of depth 1 differs from it in the history only. The guard fails here before it compares a file, so the form of
# the files does not matter.
copy crlf shallow
A="$T/shallow/checkout"
TOP="$(commit_tree "$A" -p HEAD "$(small_tree "$A")")"
git -C "$A" update-ref HEAD "$TOP"
passes shallow shallow-full
git clone -q --depth 1 "file://$A" "$T/shallow/clone" 2> "$T/clone.log" \
  || { cat "$T/clone.log" >&2; fail "control shallow: the clone failed"; }
mv "$A" "$T/shallow/full"
mv "$T/shallow/clone" "$A"
test "$(git -C "$A" rev-list --count HEAD)" -eq 1 || fail "control shallow: the clone is not of depth 1"
CHECKOUT="$(CDPATH= cd -- "$A" && pwd -P)"
fails_with shallow shallow "FAIL: commit $BASE is not in the history of $CHECKOUT (a shallow clone?), so the earlier compiler cannot be compared with it"
mv "$CHECKOUT/.git" "$T/shallow/history"
fails_with shallow nogit "FAIL: no Git metadata in $CHECKOUT, so the earlier compiler cannot be compared with 31ee8f6"

copy crlf unrelated
A="$T/unrelated/checkout"
HISTORY="$(git -C "$A" rev-parse HEAD)"
TREE="$(small_tree "$A")"
ROOT="$(commit_tree "$A" "$TREE")"
git -C "$A" update-ref HEAD "$ROOT"
test "$(git -C "$A" rev-list --count HEAD)" -eq 1 || fail "control unrelated: HEAD has a parent"
git -C "$A" cat-file -e "$BASE^{commit}" || fail "control unrelated: the base commit is not among the objects"
CHECKOUT="$(CDPATH= cd -- "$A" && pwd -P)"
fails_with unrelated unrelated "FAIL: commit $BASE is in $CHECKOUT but is not an ancestor of its HEAD, so the earlier compiler cannot be compared with it"
MERGE="$(commit_tree "$A" -p "$ROOT" -p "$HISTORY" "$TREE")"
git -C "$A" update-ref HEAD "$MERGE"
passes unrelated merge
echo "OK: control 7, a checkout without the base commit in its history, or without Git metadata, fails; a merge of it passes"

rm -r "$T"
echo "OK: the nine controls of the frozen guard each have their own outcome and no other"
