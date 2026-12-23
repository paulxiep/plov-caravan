#!/bin/sh
# The described matrix: every SDK's typed caller of Conformance against every SDK's described provider, and every
# start-up pair caller against every described provider. The rows are the two tables below; what runs them, and how
# each program is started, comes from the caller of this script.
#
#   pairs      Each row of pair_rows is one directed pair and the caller versions it runs at. The runner (`--pair`,
#              typed, in the described run) starts the provider, which serves Conformance at 1.2.0, and the caller of
#              that version, and checks both sides. A run is recorded from the runner's own PASS line after the runner exited
#              0. The line repeats the languages it was given and states the caller's version it read: which SDK a command
#              starts is for the commands table to get right, and only that no two languages share one is checked.
#   startup    Each row of startup_rows is one caller and one provider, started from their settings alone. The
#              runner runs every `pair` case of startup.json; the cases that ran are read from its PASS lines, after
#              it exited 0.
#   selftest   Shows, with a fake runner and no SDK, that the unmodified tables pass, and that a removed row, a
#              repeated row, a failing run, a run with no PASS line, a missing start-up case and an unusable commands
#              table each fail with their own message. The changes are made to copies of this script.
#
# What ran is compared, sorted and with repeats kept, with an expectation written apart from the rows, as the product
# of the languages, versions and cases (expected_runs, expected_cases), so a row that is left out, repeated or added
# fails. A new SDK or caller version is added to the rows and to the expectation.
#
# Usage: sh conformance/described-matrix.sh pairs   RUNNER VECTORS DESCRIPTIONS COMMANDS
#        sh conformance/described-matrix.sh startup RUNNER VECTORS COMMANDS
#        sh conformance/described-matrix.sh selftest
#   RUNNER         the conformance runner
#   VECTORS        the directory of wire-v2.json, versions.json and startup.json
#   DESCRIPTIONS   the directory of conformance-<version>.interface.json
#   COMMANDS       a file with one line `<language>|<role>|<command>` for each program. The languages are go, jvm, py,
#                  rs and ts; the roles are caller, provider and startup-caller. The runner splits a command on
#                  whitespace, with no shell. In a caller's command {version} stands for the caller's version; a
#                  caller without it is built for 1.2.0 alone.
set -eu

PROVIDER_VERSION=1.2.0

fail() { echo "FAIL: $*" >&2; exit 1; }
usage() { sed -n 's/^# \(Usage: .*\)/\1/p; s/^#        \(sh conformance.*\)/       \1/p' "$0" >&2; exit 2; }

# ---- the rows ----------------------------------------------------------------------------------------------------

# caller|provider|caller versions
pair_rows() {
  cat <<'ROWS'
go|go|1.2.0 1.1.0 1.3.0
go|jvm|1.2.0 1.1.0 1.3.0
go|py|1.2.0 1.1.0 1.3.0
go|rs|1.2.0 1.1.0 1.3.0
go|ts|1.2.0 1.1.0 1.3.0
jvm|go|1.2.0 1.1.0 1.3.0
jvm|jvm|1.2.0 1.1.0 1.3.0
jvm|py|1.2.0 1.1.0 1.3.0
jvm|rs|1.2.0 1.1.0 1.3.0
jvm|ts|1.2.0 1.1.0 1.3.0
py|go|1.2.0 1.1.0 1.3.0
py|jvm|1.2.0 1.1.0 1.3.0
py|py|1.2.0 1.1.0 1.3.0
py|rs|1.2.0 1.1.0 1.3.0
py|ts|1.2.0 1.1.0 1.3.0
rs|go|1.2.0
rs|jvm|1.2.0
rs|py|1.2.0
rs|rs|1.2.0
rs|ts|1.2.0
ts|go|1.2.0 1.1.0 1.3.0
ts|jvm|1.2.0 1.1.0 1.3.0
ts|py|1.2.0 1.1.0 1.3.0
ts|rs|1.2.0 1.1.0 1.3.0
ts|ts|1.2.0 1.1.0 1.3.0
ROWS
}

# start-up caller|provider
startup_rows() {
  cat <<'ROWS'
go|go
go|jvm
go|py
go|rs
go|ts
jvm|go
jvm|jvm
jvm|py
jvm|rs
jvm|ts
ts|go
ts|jvm
ts|py
ts|rs
ts|ts
ROWS
}

# ---- the expectation, written apart from the rows ----------------------------------------------------------------

PROVIDERS="go jvm py rs ts"

expected_runs() {
  for provider in $PROVIDERS; do
    for version in 1.1.0 1.2.0 1.3.0; do
      for caller in go jvm py ts; do echo "$caller->$provider@$version"; done
    done
    # The Rust caller is built from one description, the provider's.
    echo "rs->$provider@1.2.0"
  done
}

# expected_cases STARTUP_JSON: every case of the file's `pair` section, for every caller and provider.
expected_cases() {
  awk '/^  "pair": \[/{p=1} /^  \]/{p=0} p && /^      "id": /' "$1" | sed 's/^      "id": "//; s/",\{0,1\}$//' > "$T/case-ids"
  test "$(wc -l < "$T/case-ids")" -eq 4 || fail "$1 does not hold 4 pair cases"
  for provider in $PROVIDERS; do
    while IFS= read -r id; do
      for caller in go jvm ts; do echo "$caller->$provider:$id"; done
    done < "$T/case-ids"
  done
}

# compare WHAT COUNT EXPECTED RAN: the two lists hold the same COUNT lines, each as often in one as in the other.
compare() {
  LC_ALL=C sort "$3" > "$3.sorted"
  LC_ALL=C sort "$4" > "$4.sorted"
  test "$(wc -l < "$3")" -eq "$2" || fail "the expectation holds $(wc -l < "$3") $1 entries, not $2"
  LC_ALL=C uniq -d "$3.sorted" > "$3.repeated"
  test ! -s "$3.repeated" || fail "the $1 expectation repeats $(tr '\n' ' ' < "$3.repeated")"
  cmp -s "$3.sorted" "$4.sorted" && return
  LC_ALL=C uniq "$4.sorted" > "$4.once"
  LC_ALL=C comm -23 "$3.sorted" "$4.once" | sed "s/^/FAIL: $1 missing: /" >&2
  LC_ALL=C uniq -d "$4.sorted" | sed "s/^/FAIL: $1 repeated: /" >&2
  LC_ALL=C comm -13 "$3.sorted" "$4.once" | sed "s/^/FAIL: $1 not expected: /" >&2
  fail "the $1 that ran are not the $2 expected"
}

# ---- the commands ------------------------------------------------------------------------------------------------

# distinct_commands: no program stands in the table under two languages or roles, which would count one SDK as another.
distinct_commands() {
  sed 's/^[^|]*|[^|]*|//' "$COMMANDS" | LC_ALL=C sort | uniq -d > "$T/shared"
  test ! -s "$T/shared" || fail "the commands table gives one command twice: $(head -n 1 "$T/shared")"
}

# command_of LANGUAGE ROLE: the one command the table gives, in $COMMAND.
command_of() {
  awk -F'|' -v l="$1" -v r="$2" '$1 == l && $2 == r { sub(/^[^|]*\|[^|]*\|/, ""); print }' "$COMMANDS" > "$T/command"
  test "$(wc -l < "$T/command")" -eq 1 || fail "the commands table has $(wc -l < "$T/command") lines for the $2 of $1, not 1"
  COMMAND=$(cat "$T/command")
  test -n "$COMMAND" || fail "the commands table has an empty command for the $2 of $1"
}

# run NAME ARGUMENTS...: the runner with ARGUMENTS; its standard output is shown, and kept in $T/out. The runner gets no
# standard input, which is the table being read.
run() {
  name="$1"; shift
  status=0
  "$RUNNER" "$@" < /dev/null > "$T/out" || status=$?
  cat "$T/out"
  test "$status" -eq 0 || fail "$name: the runner exited $status"
}

# ---- the two runs ------------------------------------------------------------------------------------------------

pairs() {
  distinct_commands
  pair_rows > "$T/rows"
  : > "$T/runs"
  while IFS='|' read -r caller provider versions; do
    command_of "$provider" provider
    provider_command=$COMMAND
    command_of "$caller" caller
    caller_command=$COMMAND
    for version in $versions; do
      name="$caller->$provider@$version"
      set -- --vectors "$VECTORS/wire-v2.json" --versions "$VECTORS/versions.json" \
        --description "$DESCRIPTIONS/conformance-$PROVIDER_VERSION.interface.json" --typed-caller
      case "$caller_command" in
        *"{version}"*)
          set -- "$@" --caller-description "$DESCRIPTIONS/conformance-$version.interface.json"
          command=$(printf '%s\n' "$caller_command" | sed "s/{version}/$version/g")
          ;;
        *)
          test "$version" = "$PROVIDER_VERSION" || fail "$name: the caller's command has no {version}, so it is built for $PROVIDER_VERSION alone"
          command=$caller_command
          ;;
      esac
      run "$name" "$@" --pair "$caller:$command=$provider:$provider_command"
      # From the PASS line, not from the row: no line, no run.
      sed -n "s/^PASS \[pair \([a-z]*\):.*=\([a-z]*\):.*, described Conformance@\([0-9.]*\) calling Conformance@$PROVIDER_VERSION\]\$/\1->\2@\3/p" "$T/out" >> "$T/runs"
    done
  done < "$T/rows"
  expected_runs > "$T/runs-expected"
  compare "described runs" 65 "$T/runs-expected" "$T/runs"
  n=$(sed 's/@.*//' "$T/runs" | LC_ALL=C sort -u | wc -l)
  test "$n" -eq 25 || fail "$n directed pairs ran, not 25"
  echo "OK: all $n directed described pairs and $(wc -l < "$T/runs") versioned runs passed"
}

startup() {
  distinct_commands
  startup_rows > "$T/rows"
  : > "$T/cases"
  while IFS='|' read -r caller provider; do
    command_of "$provider" provider
    provider_command=$COMMAND
    command_of "$caller" startup-caller
    run "$caller->$provider" --startup-vectors "$VECTORS/startup.json" \
      --startup-provider-cmd "$provider_command" --startup-caller-cmd "$COMMAND"
    sed -n "s/^PASS \[startup pair \(.*\)\]\$/$caller->$provider:\1/p" "$T/out" >> "$T/cases"
  done < "$T/rows"
  expected_cases "$VECTORS/startup.json" > "$T/cases-expected"
  compare "start-up cases" 60 "$T/cases-expected" "$T/cases"
  n=$(sed 's/:.*//' "$T/cases" | LC_ALL=C sort -u | wc -l)
  test "$n" -eq 15 || fail "$n start-up pairs ran, not 15"
  echo "OK: all $n described start-up pairs and $(wc -l < "$T/cases") case executions passed"
}

# ---- the selftest ------------------------------------------------------------------------------------------------

# The fake runner takes the flags the real one is given here, refuses a run without them, and answers with the real
# one's PASS lines. It reads the caller's version from the description it is given and compares it with the one in the
# caller's command. FAKE_FAIL names a run it fails (`go->py@1.1.0`, or `go->py` for a start-up pair), FAKE_SILENT one it
# passes without a PASS line, and FAKE_SKIP a start-up case it leaves out of every run.
fake_runner() {
  cat <<'FAKE'
#!/bin/sh
set -eu
die() { echo "fake runner: $*" >&2; exit 2; }
typed= description= version= pair= vectors= versions= startup= provider= caller=
while [ "$#" -gt 0 ]; do
  case $1 in
    --typed-caller) typed=yes; shift; continue ;;
    --vectors) vectors=$2 ;;
    --versions) versions=$2 ;;
    --description) description=${2##*/} ;;
    --caller-description) version=${2##*/conformance-}; version=${version%.interface.json} ;;
    --pair) pair=$2 ;;
    --startup-vectors) startup=$2 ;;
    --startup-provider-cmd) provider=$2 ;;
    --startup-caller-cmd) caller=$2 ;;
    *) die "not modelled: $1" ;;
  esac
  shift 2
done
test -z "$(cat)" || die "standard input is not empty"
answer() {
  if [ "$1" = "${FAKE_FAIL:-}" ]; then echo "FAIL [$1]: as the test asked" >&2; exit 1; fi
  [ "$1" != "${FAKE_SILENT:-}" ] || exit 0
}
if [ -n "$pair" ]; then
  test -f "$vectors" && test -f "$versions" && test -n "$typed" && test "$description" = conformance-1.2.0.interface.json || die "a flag of the described run is missing"
  client=${pair%%=*}
  server=${pair#*=}
  case "$client" in
    *" --version "*) test "${client##* --version }" = "$version" || die "$client is given the description of $version" ;;
    *) test -z "$version" || die "$client is not built for a version"; version=1.2.0 ;;
  esac
  answer "${client%%:*}->${server%%:*}@$version"
  echo "PASS [pair $pair, described Conformance@$version calling Conformance@1.2.0]"
else
  answer "${caller#fake-startup-caller-}->${provider#fake-provider-}"
  sed -n '/^  "pair": \[/,$s/^      "id": "\(.*\)",$/\1/p' "$startup" | while IFS= read -r id; do
    [ "$id" = "${FAKE_SKIP:-}" ] || echo "PASS [startup pair $id]"
  done
  echo "PASS [startup-pair]"
fi
FAKE
}

# shows NAME STATUS MESSAGE COMMAND...: the command exits STATUS and writes a line that starts with MESSAGE.
shows() {
  name="$1"; want="$2"; message="$3"; shift 3
  status=0
  "$@" > "$T/selftest.out" 2>&1 || status=$?
  test "$status" -eq "$want" || { tail -5 "$T/selftest.out" >&2; fail "selftest: $name: exit status $status, not $want"; }
  awk -v m="$message" 'index($0, m) == 1 { found = 1 } END { exit !found }' "$T/selftest.out" \
    || { tail -5 "$T/selftest.out" >&2; fail "selftest: $name: no line starts with: $message"; }
  echo "OK: selftest: $name: $message"
}

# changed NAME SED_SCRIPT: a copy of this script with a change, which must be one, in $T/NAME.sh.
changed() {
  sed "$2" "$0" > "$T/$1.sh"
  if cmp -s "$0" "$T/$1.sh"; then fail "selftest: the change $1 changed nothing"; fi
}

selftest() {
  vectors=$(cd "$(dirname "$0")" && pwd)/vectors
  fake_runner > "$T/runner"
  chmod +x "$T/runner"
  for l in $PROVIDERS; do
    case "$l" in
      rs) echo "$l|caller|fake-caller-$l" ;;
      *) echo "$l|caller|fake-caller-$l --version {version}" ;;
    esac
    echo "$l|provider|fake-provider-$l"
    echo "$l|startup-caller|fake-startup-caller-$l"
  done > "$T/commands"
  P="pairs $T/runner $vectors $T $T/commands"
  S="startup $T/runner $vectors $T/commands"

  shows "the unmodified pairs" 0 "OK: all 25 directed described pairs and 65 versioned runs passed" sh "$0" $P
  shows "the unmodified start-up pairs" 0 "OK: all 15 described start-up pairs and 60 case executions passed" sh "$0" $S

  changed removed-pair '/^py|jvm|/d'
  shows "a removed pair" 1 "FAIL: described runs missing: py->jvm@1.3.0" sh "$T/removed-pair.sh" $P
  changed removed-version 's/^jvm|ts|.*/jvm|ts|1.2.0 1.1.0/'
  shows "a removed version" 1 "FAIL: described runs missing: jvm->ts@1.3.0" sh "$T/removed-version.sh" $P
  changed repeated-pair '/^rs|go|/p'
  shows "a repeated pair" 1 "FAIL: described runs repeated: rs->go@1.2.0" sh "$T/repeated-pair.sh" $P
  changed removed-startup '/^ts|jvm$/d'
  shows "a removed start-up pair" 1 "FAIL: start-up cases missing: ts->jvm:pair-token-wrong" sh "$T/removed-startup.sh" $S
  changed repeated-startup '/^jvm|go$/p'
  shows "a repeated start-up pair" 1 "FAIL: start-up cases repeated: jvm->go:pair-token-absent" sh "$T/repeated-startup.sh" $S
  # A row for a caller version its program is not built for.
  changed fixed-version 's/^rs|ts|.*/rs|ts|1.3.0/'
  shows "a version the caller is not built for" 1 "FAIL: rs->ts@1.3.0: the caller's command has no {version}" sh "$T/fixed-version.sh" $P

  shows "a failing run" 1 "FAIL: jvm->py@1.1.0: the runner exited 1" env FAKE_FAIL="jvm->py@1.1.0" sh "$0" $P
  shows "a failing start-up pair" 1 "FAIL: go->jvm: the runner exited 1" env FAKE_FAIL="go->jvm" sh "$0" $S
  shows "a run with no PASS line" 1 "FAIL: described runs missing: ts->rs@1.2.0" env FAKE_SILENT="ts->rs@1.2.0" sh "$0" $P
  shows "a missing start-up case" 1 "FAIL: start-up cases missing: jvm->rs:pair-peer-trailing-slash" env FAKE_SKIP=pair-peer-trailing-slash sh "$0" $S

  grep -v '^py|provider|' "$T/commands" > "$T/commands-missing"
  shows "a program missing from the commands" 1 "FAIL: the commands table has 0 lines for the provider of py, not 1" \
    sh "$0" startup "$T/runner" "$vectors" "$T/commands-missing"
  sed '/^go|startup-caller|/{p;s/$/-2/;}' "$T/commands" > "$T/commands-repeated"
  shows "a program repeated in the commands" 1 "FAIL: the commands table has 2 lines for the startup-caller of go, not 1" \
    sh "$0" startup "$T/runner" "$vectors" "$T/commands-repeated"
  sed 's/^jvm|provider|.*/jvm|provider|fake-provider-go/' "$T/commands" > "$T/commands-shared"
  shows "one program under two languages" 1 "FAIL: the commands table gives one command twice: fake-provider-go" \
    sh "$0" startup "$T/runner" "$vectors" "$T/commands-shared"
  echo "OK: the described matrix passes unmodified and each change to it fails with its own message"
}

# ------------------------------------------------------------------------------------------------------------------

mode="${1:-}"
case "$mode:$#" in
  pairs:5) RUNNER="$2"; VECTORS="$3"; DESCRIPTIONS="$4"; COMMANDS="$5" ;;
  startup:4) RUNNER="$2"; VECTORS="$3"; COMMANDS="$4" ;;
  selftest:1) ;;
  *) usage ;;
esac
T=$(mktemp -d)
trap 'rm -r "$T"' EXIT
"$mode"
