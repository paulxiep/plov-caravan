#!/bin/sh
# Controls for tools/verify/root-module.sh: twelve checks, eight in seven copies of the workspace and four in four
# small modules made for them, ten that must fail and two that must pass. Each makes one change, runs the check on
# its copy or module, and requires the outcome that change must have and no other. Controls 5 and 6 share a copy, so
# that the one line taken out between them is all that differs. The workspace given is never edited.
#
# Usage: sh tools/verify/root-module-controls.sh <workspace>
#
# Three run the whole check:
#   1. An assertion of the earlier compiler's tests is turned round: the tests of internal/compiler must fail, and
#      no other package's.
#   2. A package is added at the top level with one failing test: its tests must fail, and no other package's. A
#      list of package names in the check would never reach it.
#   3. A package is added at the top level whose tests pass and whose non-test source calls panic: vet and every
#      test must pass, and the panic check must fail naming that file and line.
#
# Three run the panic check alone, tools/verify/root-module-panic.sh, since vet and the tests have nothing to say
# about them:
#   4. A directory is added whose only Go file builds on Windows alone, and it calls panic. The Go tool lists no
#      package there on this platform; the check must fail naming that file all the same.
#   5. A generated file is added that calls panic, with a license comment above its generated-code line: the check
#      must pass.
#   6. The same file without its generated-code line: the check must fail naming it.
#
# Two run the import check alone, tools/verify/root-module-imports.sh:
#   7. The package of the definition's types is given a file, built for Windows alone, that imports os/exec: the
#      check must fail naming that package, for that dependency and that system. A checked package that imports
#      it is named too, so the control allows more lines, and none for another dependency or another system.
#   8. A package is added at the top level that imports the earlier compiler, in a file built for Windows alone: the
#      check must fail naming that package and that system, and no other package or system.
#
# Four run on a module of a few lines, so that none waits for the tests of the workspace. Three of them run
# tools/verify/root-module-groups.sh alone, which tests one package in two runs:
#   9. A healthy package, with a test, a skipped test, a fuzz target and an example outside the second group and a
#      test in it: the check must pass and count each once.
#  10. The package's TestMain leaves one test out of the first run, and the pattern does not match it for the
#      second: the check must fail naming that test.
#  11. The package's TestMain lets the first run skip nothing, so the test of the second group runs in both: the
#      check must fail naming it.
#
# One runs the whole check, on a module that has the path of this one and an internal/resolve of its own:
#  12. A test of the second group fails: the check must fail, in internal/resolve and no other package.
#
# It needs no network once the module's dependencies are in the module cache.
set -eu

WS="${1:?usage: root-module-controls.sh <workspace>}"
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)"
MODULE=github.com/paulxiep/caravan
T="$(mktemp -d)"
PANIC_FAIL='FAIL: a call to panic in a non-test Go file of the root module'

fail() { echo "FAIL: $*" >&2; exit 1; }

# copy <name>: a new copy of the workspace at $T/<name>, named so that each control's paths are its own.
copy() {
  mkdir "$T/$1"
  cp -a "$WS"/. "$T/$1"/
}

# run <name>: the whole check on the copy, its output kept; it must fail.
run() {
  if sh "$HERE/root-module.sh" "$T/$1" "$T/$1.mod" > "$T/$1.log" 2>&1; then
    cat "$T/$1.log" >&2
    fail "control $1: the check passed"
  fi
}

# panic_check <name>: the panic check alone on the copy, its output kept; its exit status is returned. It reads the
# module file control 3's run wrote, which holds no path of its own copy.
panic_check() {
  sh "$HERE/root-module-panic.sh" "$T/$1" "$T/panic.mod" > "$T/$1.log" 2>&1
}

# failed_packages <name>: the packages whose tests failed, one per line, as `go test` reports them.
failed_packages() {
  sed -n 's/^FAIL[[:space:]]\{1,\}\([^[:space:]]\{1,\}\)[[:space:]].*$/\1/p' "$T/$1.log" | sort -u
}

# only_package_failed <name> <package>
only_package_failed() {
  got="$(failed_packages "$1")"
  [ "$got" = "$2" ] || { cat "$T/$1.log" >&2; fail "control $1: expected only $2 to fail, got: $(echo "$got" | tr '\n' ' ')"; }
  if grep -qE '(: call to panic$|^panicscan: )' "$T/$1.log"; then
    cat "$T/$1.log" >&2
    fail "control $1: the panic check ran after a failing test"
  fi
}

# names_call <name> <path:line:column>: the check failed on exactly that call.
names_call() {
  grep -qxF "$2: call to panic" "$T/$1.log" || { cat "$T/$1.log" >&2; fail "control $1: the check did not name $2"; }
  test "$(grep -c ': call to panic$' "$T/$1.log")" -eq 1 || { cat "$T/$1.log" >&2; fail "control $1: the check named more than one call"; }
  grep -qxF "$PANIC_FAIL" "$T/$1.log" || { cat "$T/$1.log" >&2; fail "control $1: the check did not fail on the call"; }
}

# 1. An assertion turned round.
copy assertion
F="$T/assertion/internal/compiler/compile_test.go"
test "$(grep -cF 'if !bytes.Equal(got, want) {' "$F")" -eq 1 || fail "control assertion: the assertion to turn round is not there exactly once"
sed 's/if !bytes\.Equal(got, want) {/if bytes.Equal(got, want) {/' "$F" > "$F.new" && mv "$F.new" "$F"
test "$(grep -cF 'if bytes.Equal(got, want) {' "$F")" -eq 1 || fail "control assertion: the edit did not take"
run assertion
only_package_failed assertion "$MODULE/internal/compiler"
for target in dev-bootstrap dev-inproc dev-rabbitmq-flip; do
  grep -qF -- "--- FAIL: TestSpecJSON/invoice-parse-$target " "$T/assertion.log" \
    || { cat "$T/assertion.log" >&2; fail "control assertion: TestSpecJSON/invoice-parse-$target did not fail"; }
done
echo "OK: control 1, an assertion of the earlier compiler's tests turned round, fails in internal/compiler alone"

# 2. A new top-level package with a failing test.
copy newpackage
mkdir "$T/newpackage/zzcontrol"
printf 'package zzcontrol\n\nfunc Answer() int { return 1 }\n' > "$T/newpackage/zzcontrol/zzcontrol.go"
printf 'package zzcontrol\n\nimport "testing"\n\nfunc TestAnswer(t *testing.T) {\n\tif Answer() != 2 {\n\t\tt.Fatal("control: this test fails")\n\t}\n}\n' > "$T/newpackage/zzcontrol/zzcontrol_test.go"
run newpackage
only_package_failed newpackage "$MODULE/zzcontrol"
grep -qF -- '--- FAIL: TestAnswer ' "$T/newpackage.log" || { cat "$T/newpackage.log" >&2; fail "control newpackage: TestAnswer did not fail"; }
echo "OK: control 2, a new top-level package with a failing test, fails in that package alone"

# 3. A new top-level package with passing tests and a call to panic in its non-test source.
copy panic
mkdir "$T/panic/zzcontrol"
printf 'package zzcontrol\n\nfunc Answer(n int) int {\n\tif n < 0 {\n\t\tpanic("control")\n\t}\n\treturn n\n}\n' > "$T/panic/zzcontrol/zzcontrol.go"
printf 'package zzcontrol\n\nimport "testing"\n\nfunc TestAnswer(t *testing.T) {\n\tif Answer(2) != 2 {\n\t\tt.Fatal("unexpected")\n\t}\n}\n' > "$T/panic/zzcontrol/zzcontrol_test.go"
run panic
got="$(failed_packages panic)"
[ -z "$got" ] || { cat "$T/panic.log" >&2; fail "control panic: tests failed in: $(echo "$got" | tr '\n' ' ')"; }
grep -qE "^ok[[:space:]]+$MODULE/zzcontrol[[:space:]]" "$T/panic.log" || { cat "$T/panic.log" >&2; fail "control panic: the new package's tests did not pass"; }
names_call panic zzcontrol/zzcontrol.go:5:3
echo "OK: control 3, a new top-level package whose source calls panic, passes vet and tests and fails the panic check"

# 4. A directory whose only Go file builds on Windows alone.
copy windows
mkdir "$T/windows/zzcontrol"
printf 'package zzcontrol\n\nfunc Fail() { panic("control") }\n' > "$T/windows/zzcontrol/check_windows.go"
if [ "$(go env GOOS)" != windows ]; then
  listed="$(cd "$T/windows" && GOWORK=off go list -modfile="$T/panic.mod" ./...)"
  if printf '%s\n' "$listed" | grep -qxF "$MODULE/zzcontrol"; then
    fail "control windows: the Go tool lists the directory as a package here, so the control proves nothing"
  fi
fi
if panic_check windows; then
  cat "$T/windows.log" >&2
  fail "control windows: the check passed"
fi
names_call windows zzcontrol/check_windows.go:3:15
echo "OK: control 4, a directory whose only file builds on Windows alone, fails the panic check"

# 5. A generated file under a license comment.
copy generated
mkdir "$T/generated/zzcontrol"
printf 'package zzcontrol\n\nfunc Answer() int { return 1 }\n' > "$T/generated/zzcontrol/zzcontrol.go"
G="$T/generated/zzcontrol/gen.go"
printf '// Copyright Example\n\n// Code generated by a control. DO NOT EDIT.\npackage zzcontrol\n\nfunc Fail() { panic("control") }\n' > "$G"
if ! panic_check generated; then
  cat "$T/generated.log" >&2
  fail "control generated: the check failed on a generated file"
fi
grep -qE '^panicscan: no call to panic in [0-9]+ non-test Go files$' "$T/generated.log" || { cat "$T/generated.log" >&2; fail "control generated: the check did not report a clean walk"; }
echo "OK: control 5, a generated file under a license comment, passes the panic check"

# 6. The same file without its generated-code line.
test "$(grep -c '^// Code generated by a control\. DO NOT EDIT\.$' "$G")" -eq 1 || fail "control generated: the line to remove is not there exactly once"
sed '/^\/\/ Code generated by a control\. DO NOT EDIT\.$/d' "$G" > "$G.new" && mv "$G.new" "$G"
test "$(grep -c 'DO NOT EDIT' "$G")" -eq 0 || fail "control generated: the edit did not take"
if panic_check generated; then
  cat "$T/generated.log" >&2
  fail "control generated: the check passed without the generated-code line"
fi
names_call generated zzcontrol/gen.go:5:15
echo "OK: control 6, the same file without its generated-code line, fails the panic check"

# 7. A package that reads a definition made to depend on os/exec where it is built for Windows.
copy imports
test -d "$T/imports/definition" || fail "control imports: no definition package to change"
printf 'package definition\n\nimport _ "os/exec"\n' > "$T/imports/definition/zzcontrol_windows.go"
if sh "$HERE/root-module-imports.sh" "$T/imports" "$T/panic.mod" > "$T/imports.log" 2>&1; then
  cat "$T/imports.log" >&2
  fail "control imports: the check passed"
fi
grep -qxF './definition depends on os/exec when built for windows' "$T/imports.log" || { cat "$T/imports.log" >&2; fail "control imports: the check did not name ./definition, os/exec and windows"; }
others="$(grep ' when built for ' "$T/imports.log" | grep -cv ' depends on os/exec when built for windows$' || true)"
test "$others" -eq 0 || { cat "$T/imports.log" >&2; fail "control imports: the check named another dependency or another system"; }
grep -qxF 'FAIL: a package that reads a definition depends on a package it must not' "$T/imports.log" || { cat "$T/imports.log" >&2; fail "control imports: the check did not fail on the dependency"; }
echo "OK: control 7, a package that reads a definition made to depend on os/exec on Windows alone, fails the import check"

# 8. A package that is not the command made to import the earlier compiler where it is built for Windows.
copy earlier
mkdir "$T/earlier/zzcontrol"
printf 'package zzcontrol\n\nfunc Answer() int { return 1 }\n' > "$T/earlier/zzcontrol/zzcontrol.go"
printf 'package zzcontrol\n\nimport _ "%s/internal/compiler"\n' "$MODULE" > "$T/earlier/zzcontrol/earlier_windows.go"
if sh "$HERE/root-module-imports.sh" "$T/earlier" "$T/panic.mod" > "$T/earlier.log" 2>&1; then
  cat "$T/earlier.log" >&2
  fail "control earlier: the check passed"
fi
got="$(grep ' when built for ' "$T/earlier.log" || true)"
[ "$got" = "$MODULE/zzcontrol depends on the earlier compiler when built for windows" ] || { cat "$T/earlier.log" >&2; fail "control earlier: the check did not name $MODULE/zzcontrol on windows, and nothing else"; }
grep -qxF 'FAIL: a package other than the command depends on the earlier compiler' "$T/earlier.log" || { cat "$T/earlier.log" >&2; fail "control earlier: the check did not fail on the import"; }
echo "OK: control 8, a package that is not the command made to import the earlier compiler on Windows alone, fails the import check"

# module <name> <path>: a module of its own at $T/<name>, with the Go version of the workspace.
module() {
  mkdir "$T/$1"
  { printf 'module %s\n\n' "$2"; grep '^go ' "$WS/go.mod"; } > "$T/$1/go.mod"
  : > "$T/$1/go.sum"
}

# grouped <name>: a module whose one package is healthy, with four tests outside the second group and one in it.
GROUPS_PACKAGE=example.invalid/groups
grouped() {
  module "$1" "$GROUPS_PACKAGE"
  cp "$T/$1/go.mod" "$T/$1.mod"
  printf 'package groups\n\nfunc Answer() int { return 1 }\n' > "$T/$1/groups.go"
  cat > "$T/$1/groups_test.go" <<'GO'
package groups

import (
	"fmt"
	"testing"
)

func TestPlain(t *testing.T) {}

func TestSkipped(t *testing.T) { t.Skip("control") }

func FuzzSeed(f *testing.F) {
	f.Add(1)
	f.Fuzz(func(t *testing.T, n int) {})
}

func ExampleAnswer() {
	fmt.Println(Answer())
	// Output: 1
}

func TestFollowedThing(t *testing.T) {}
GO
}

# main_sets_skip <name> <expression>: the package is given a TestMain that, in a run told to skip tests, tells it to
# skip what the Go expression says, in which `told` is what it was told.
main_sets_skip() {
  cat > "$T/$1/main_test.go" <<GO
package groups

import (
	"flag"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	flag.Parse()
	skip := flag.Lookup("test.skip")
	if told := skip.Value.String(); told != "" {
		if err := skip.Value.Set($2); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}
GO
}

# groups_check <name>: the check of the two runs alone on the module, its output kept; its exit status is returned.
groups_check() {
  sh "$HERE/root-module-groups.sh" "$T/$1" "$T/$1.mod" "$GROUPS_PACKAGE" '^TestFollowed' > "$T/$1.log" 2>&1
}

# names_test <name> <line>: the check of the two runs failed on that one test.
names_test() {
  if groups_check "$1"; then
    cat "$T/$1.log" >&2
    fail "control $1: the check passed"
  fi
  got="$(grep -E '^FAIL: .+ (ran in neither run|ran [0-9]+ times|is not in the list of the tests of .+)$' "$T/$1.log" || true)"
  [ "$got" = "$2" ] || { cat "$T/$1.log" >&2; fail "control $1: the check did not name that test, and no other"; }
  grep -qxF "FAIL: the two runs of $GROUPS_PACKAGE did not run each of its tests once" "$T/$1.log" \
    || { cat "$T/$1.log" >&2; fail "control $1: the check did not fail on the count"; }
}

# 9. A healthy package.
grouped healthy
if ! groups_check healthy; then
  cat "$T/healthy.log" >&2
  fail "control healthy: the check failed"
fi
grep -qxF "OK: each of the 5 tests of $GROUPS_PACKAGE ran once: 4 without ^TestFollowed and 1 by it" "$T/healthy.log" \
  || { cat "$T/healthy.log" >&2; fail "control healthy: the check did not count the five tests"; }
echo "OK: control 9, a healthy package, passes the check of its two runs with each test counted once"

# 10. A test that neither run runs.
grouped neither
printf 'package groups\n\nimport "testing"\n\nfunc TestLeftOut(t *testing.T) {}\n' > "$T/neither/left_test.go"
main_sets_skip neither 'told + "|^TestLeftOut$"'
names_test neither "FAIL: TestLeftOut of $GROUPS_PACKAGE ran in neither run"
echo "OK: control 10, a test that neither run runs, fails the check by name"

# 11. A test that both runs run.
grouped both
main_sets_skip both '""'
names_test both "FAIL: TestFollowedThing of $GROUPS_PACKAGE ran 2 times"
echo "OK: control 11, a test that both runs run, fails the check by name"

# 12. A failing test in the second group alone.
module slow "$MODULE"
mkdir -p "$T/slow/conformance/wire" "$T/slow/internal/resolve" "$T/slow/zzcontrol"
printf 'package resolve\n' > "$T/slow/internal/resolve/resolve.go"
printf 'package resolve\n\nimport "testing"\n\nfunc TestPlain(t *testing.T) {}\n\nfunc TestFollowedThing(t *testing.T) { t.Fatal("control: this test fails") }\n' > "$T/slow/internal/resolve/resolve_test.go"
printf 'package zzcontrol\n' > "$T/slow/zzcontrol/zzcontrol.go"
printf 'package zzcontrol\n\nimport "testing"\n\nfunc TestPlain(t *testing.T) {}\n' > "$T/slow/zzcontrol/zzcontrol_test.go"
run slow
only_package_failed slow "$MODULE/internal/resolve"
for package in zzcontrol internal/resolve; do
  grep -qE "^ok[[:space:]]+$MODULE/${package}[[:space:]]" "$T/slow.log" \
    || { cat "$T/slow.log" >&2; fail "control slow: a run of $package without the failing test did not pass"; }
done
grep -qF -- '--- FAIL: TestFollowedThing ' "$T/slow.log" || { cat "$T/slow.log" >&2; fail "control slow: TestFollowedThing did not fail"; }
echo "OK: control 12, a failing test of the second group, fails the check in internal/resolve alone"

rm -r "$T"
echo "OK: the twelve controls of the root module check each have their own outcome and no other"
