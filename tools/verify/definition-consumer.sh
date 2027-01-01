#!/bin/sh
# A definition loaded and validated from a user's position: testdata/consumer, a program that imports Caravan's public
# packages alone, is built in a module of its own outside the repository.
#
# Usage: sh tools/verify/definition-consumer.sh <workspace>
#   workspace  a copy of the repository; nothing in it is written
#
# It has three parts:
#   1. It loads one definition of the current format, and is told that one without a version states none.
#   2. It validates a loaded definition and an equal one built in Go, changes them and changes them back. The codes, how
#      often each is there, the verdicts, the pointers and the positions are compared in the program itself.
#   3. It validates with no source tree and an empty environment while a filter of system calls is installed, which
#      ends the process as soon as it opens a file, looks for one, makes a socket or starts a program. It must end by
#      itself and say what it found.
#
# The controls of the third part are the same program with one more thing done inside the call to Validate: a file is
# read, a time zone is loaded, a socket is made. Each must be ended by the filter: by the signal SIGSYS, after it began
# to validate and before it said anything of it. With no filter each must say what the program says, so that nothing
# but the filter can have ended it.
#
# The module's go.mod replaces Caravan and its description reader with the workspace. It needs no network once the
# root module's dependencies are in the module cache. The third part needs Linux, on amd64 or arm64, and no privilege.
set -eu

WS="$(cd "${1:?usage: definition-consumer.sh <workspace>}" && pwd -P)"
ROOT=github.com/paulxiep/caravan
T="$(mktemp -d)"
trap 'rm -r "$T"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

export GOWORK=off GOFLAGS=-mod=mod
cp "$WS"/testdata/consumer/*.go "$T"
cp "$WS/go.sum" "$T/go.sum"
cd "$T"
go mod init example.org/consumer 2> /dev/null
go mod edit -go=1.26 -require "$ROOT@v0.0.0" -replace "$ROOT=$WS" -replace "$ROOT/conformance/wire=$WS/conformance/wire"

CONTROLS='control_file control_zone control_socket'
go vet .
go build -o consumer .
for control in $CONTROLS; do
  go vet -tags "$control" .
  go build -tags "$control" -o "$control" .
done
# Go refuses another module's internal packages too; this names them.
if go list -f '{{join .Imports "\n"}}' . | grep "^$ROOT/\(.*/\)\{0,1\}internal/"; then
  fail "the consumer imports a package internal to Caravan"
fi

./consumer load "$WS/testdata/load/definitions/shop.yaml" > current.txt || { cat current.txt >&2; fail "the definition does not load"; }
echo 'shop has 2 entries, from line 3 of caravan.yaml' | cmp - current.txt || fail "the definition is not the expected one"

code=0
./consumer load "$WS/testdata/load/definitions/version-absent.yaml" > absent.txt || code=$?
test "$code" -eq 1 || { cat absent.txt >&2; fail "exit status $code for a definition without a version, not 1"; }
grep -qF '[definition.version-missing]' absent.txt || { cat absent.txt >&2; fail "the missing version is not said"; }

./consumer validate > validate.txt || fail "what is said of a loaded definition and of one built in Go is not as expected"
echo 'a loaded definition and one built in Go are judged alike' | cmp - validate.txt || fail "the comparison did not reach its end"

# A cron trigger is not supported on a target yet, whatever its time zone. The second time zone does not exist.
cat > expected.txt << 'END'
validating
target.cron /entries/nightly/triggers/0/cron
target.cron /entries/nightly/triggers/0/cron
definition.cron-timezone /entries/nightly/triggers/0/cron/timezone
validated
END
echo validating > begun.txt
KILLED=159 # 128 and the number of SIGSYS
ulimit -c 0

# run <program> <mode>: runs it with an empty environment, keeps what it says, and sets code to its exit status.
run() {
  code=0
  env -i "./$1" "$2" > "$1.$2.txt" 2> "$1.$2.err" || code=$?
}
# told <program> <mode>: prints what a run said, for a failure.
told() { cat "$1.$2.txt" "$1.$2.err" >&2; }

run consumer watched
case "$code" in
  0) ;;
  3) told consumer watched; fail "the filter cannot be installed here, so nothing is shown" ;;
  "$KILLED") told consumer watched; fail "a validation opened a file or a socket, and the filter ended it" ;;
  *) told consumer watched; fail "exit status $code for a validation that is watched" ;;
esac
cmp expected.txt consumer.watched.txt || { told consumer watched; fail "a validation that is watched does not say what is expected"; }

for control in $CONTROLS; do
  run "$control" unwatched
  test "$code" -eq 0 || { told "$control" unwatched; fail "$control: exit status $code with no filter"; }
  cmp expected.txt "$control.unwatched.txt" || { told "$control" unwatched; fail "$control: with no filter it does not say what is expected"; }
  run "$control" watched
  test "$code" -ne 0 || { told "$control" watched; fail "$control: the filter did not end it, so the filter sees nothing"; }
  test "$code" -eq "$KILLED" || { told "$control" watched; fail "$control: exit status $code, and not $KILLED, by which the filter ends it"; }
  cmp begun.txt "$control.watched.txt" || { told "$control" watched; fail "$control: it was not ended inside the first validation"; }
done
echo "OK: a module outside Caravan loads and validates definitions through its public packages alone, and a validation opens no file and no socket"
