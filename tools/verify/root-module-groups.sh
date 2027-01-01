#!/bin/sh
# The tests of one package in two runs with the race detector, so that each run has the time limit of its own: one
# without the tests a name pattern matches, one with those alone. The two runs must together run every test of the
# package exactly once.
#
# Usage: sh tools/verify/root-module-groups.sh <workspace> <modfile> <package> <pattern>
#   workspace  a copy of the repository, or any other module; nothing in it is written
#   modfile    the alternate module file the packages build with
#   package    the package whose tests are run
#   pattern    the name pattern of the second group, given to -skip in the first run and to -run in the second
#
# `go test -list` takes no account of -skip, so what ran is read from what each run reports: both run with -v, and
# each test at the top level has one line that says it passed or was skipped. A fuzz test has one such line for its
# run on its seeds. Those names are compared with the list of all the package's tests. A test that ran in neither
# run, that ran twice, or that is not in the list fails the check by name.
#
# A run that passes shows the line with its result. A run that fails shows all it wrote, and its exit status is the
# script's.
#
# It needs no network once the module's dependencies are in the module cache.
set -eu

USAGE='usage: root-module-groups.sh <workspace> <modfile> <package> <pattern>'
WS="${1:?$USAGE}"
MODFILE="${2:?$USAGE}"
PACKAGE="${3:?$USAGE}"
PATTERN="${4:?$USAGE}"

fail() { echo "FAIL: $*" >&2; exit 1; }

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

tests "$OUT/without" -v -skip "$PATTERN"
grep -E '^ok[[:space:]]' "$OUT/without"
tests "$OUT/alone" -v -run "$PATTERN"
grep -E '^ok[[:space:]]' "$OUT/alone"

ran "$OUT/without" > "$OUT/ran-without"
ran "$OUT/alone" > "$OUT/ran-alone"
cat "$OUT/ran-without" "$OUT/ran-alone" > "$OUT/ran"

awk -v package="$PACKAGE" '
  NR == FNR { listed[$0] = 1; next }
  { runs[$0]++ }
  END {
    for (name in listed) {
      if (!(name in runs)) { printf "FAIL: %s of %s ran in neither run\n", name, package; bad = 1 }
    }
    for (name in runs) {
      if (!(name in listed)) { printf "FAIL: %s ran and is not in the list of the tests of %s\n", name, package; bad = 1 }
      else if (runs[name] != 1) { printf "FAIL: %s of %s ran %d times\n", name, package, runs[name]; bad = 1 }
    }
    exit bad
  }
' "$OUT/listed" "$OUT/ran" || fail "the two runs of $PACKAGE did not run each of its tests once"

count() { grep -c '' "$1" || true; }
echo "OK: each of the $(count "$OUT/listed") tests of $PACKAGE ran once: $(count "$OUT/ran-without") without $PATTERN and $(count "$OUT/ran-alone") by it"
