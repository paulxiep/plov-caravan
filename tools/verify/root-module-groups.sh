#!/bin/sh
# Give each group of tests its own race run and time limit. Run everything outside the named groups first,
# including any new tests. Across all runs, every test of the package must run exactly once.
#
# Usage: sh tools/verify/root-module-groups.sh <workspace> <modfile> <package> <pattern> [<pattern> ...]
#   workspace  a copy of the repository, or any other module; nothing in it is written
#   modfile    the alternate module file the packages build with
#   package    the package whose tests are run
#   pattern    one regular expression per group, matching top-level test names only
#
# `go test -list` takes no account of -skip, so what ran is read from what each run reports: all run with -v, and
# each test at the top level has one line that says it passed or was skipped. A fuzz test has one such line for its
# run on its seeds. Compare those names with the package's list. Report each missing, repeated or unlisted test.
#
# A run that passes shows the line with its result. A run that fails shows all it wrote, and its exit status is the
# script's.
#
# It needs no network once the module's dependencies are in the module cache.
set -eu

USAGE='usage: root-module-groups.sh <workspace> <modfile> <package> <pattern> [<pattern> ...]'
WS="${1:?$USAGE}"
MODFILE="${2:?$USAGE}"
PACKAGE="${3:?$USAGE}"
shift 3

fail() { echo "FAIL: $*" >&2; exit 1; }

test "$#" -gt 0 || fail "$USAGE"
for pattern do
  case "$pattern" in ''|*/*) fail "expected a top-level test pattern, got '$pattern'" ;; esac
done
skip="$(IFS='|'; printf '%s' "$*")"

cd "$WS"
OUT="$(mktemp -d)"
trap 'rm -r "$OUT"' EXIT

# tests <file> <arguments>: one `go test` of the package with the race detector, all it writes kept in the file.
tests() {
  file="$1"
  shift
  status=0
  GOWORK=off go test -race -modfile="$MODFILE" "$@" "$PACKAGE" > "$file" 2>&1 || status=$?
  if [ "$status" -ne 0 ]; then
    cat "$file"
    echo "FAIL: go test $* $PACKAGE" >&2
    exit "$status"
  fi
}

# ran <file>: the names of the tests at the top level that the run reports, one per line.
ran() { sed -nE 's/^--- (PASS|SKIP): ([^ ]+) \(.*/\2/p' "$1"; }

tests "$OUT/list" -list .
grep -E '^(Test|Fuzz|Example)' "$OUT/list" > "$OUT/listed" || fail "$PACKAGE lists no test"

group() {
  tests "$OUT/group" -v "$@"
  grep -E '^ok[[:space:]]' "$OUT/group"
  ran "$OUT/group" > "$OUT/names"
  printf '%s %s  count=%s\n' "$PACKAGE" "$*" "$(wc -l < "$OUT/names")"
  cat "$OUT/names" >> "$OUT/ran"
}

group -skip "$skip"
for pattern do
  group -run "$pattern"
done

awk -v package="$PACKAGE" '
  NR == FNR { listed[$0] = 1; next }
  { runs[$0]++ }
  END {
    for (name in listed) {
      if (!(name in runs)) { printf "FAIL: %s of %s did not run\n", name, package; bad = 1 }
    }
    for (name in runs) {
      if (!(name in listed)) { printf "FAIL: %s ran and is not in the list of the tests of %s\n", name, package; bad = 1 }
      else if (runs[name] != 1) { printf "FAIL: %s of %s ran %d times\n", name, package, runs[name]; bad = 1 }
    }
    exit bad
  }
' "$OUT/listed" "$OUT/ran" || fail "the runs of $PACKAGE did not run each of its tests once"

echo "OK: each of the $(wc -l < "$OUT/listed") tests of $PACKAGE ran once in $(($# + 1)) groups"
