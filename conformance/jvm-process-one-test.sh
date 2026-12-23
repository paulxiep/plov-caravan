#!/bin/sh
# The clean-up of conformance/jvm-process-one.sh, tested without Docker: the script may address and remove the
# containers that carry its own invocation's label, and no other, whatever else is on the machine.
#
# A fake `docker` comes first in PATH. It keeps containers (ID, name, labels, state) in files, answers only what the
# script asks (an unknown command fails loudly and fails the test), and records every command that reaches a container:
# by what it was addressed (an ID, or a name) and which container it was. Every scenario starts from a store that
# already holds somebody else's containers: one named as the script's own were (before this run's value was in the
# name), one of another program, and one that carries the labels of ANOTHER invocation of the script. When the
# scenario is about names, the fake also makes a container of exactly the name the script asks for, a moment before
# the script's own creation, so that the creation fails with the conflict Docker reports. At the end of each scenario:
#   - the script ended by itself, within its bound, with the status the scenario expects
#   - no container of somebody else was removed, killed, stopped, signalled, inspected, read or run in
#   - no command addressed a container by its name
#   - nothing the script made is left, labelled or not, and nothing that carries this run's label
#
# Scenarios (they run side by side, each in a store of its own):
#   preflight-name-taken     the name the script gives the preflight is taken by somebody else
#   case-name-taken          the name of each case is taken, after a passing preflight
#   preflight-launch-fails   the preflight's launch fails without creating anything
#   cases-launch-fail        the launch of each case fails without creating anything, after a passing preflight
#   preflight-fails-after    the preflight's launch fails after it created the container (created, not started)
#   cases-fail-after         the same for each case
#   late-creation            a container that is created only after its case gave up and the clean-up has begun
#   hup-cases                HUP, as from a terminal that is closed, while creations are in flight: status 129
#   int-twice, term-twice    a second INT, TERM during the clean-up, which is not cut short
#   int-preflight, term-preflight, int-cases, term-cases
#                            INT, TERM to the script (to its whole process group, as a terminal's INT) during the
#                            preflight and during the cases, while a creation is in flight that completes in the
#                            daemon only after the client has gone: statuses 130 and 143, and the container that
#                            appears after the client was gone is removed too
#
# Usage: sh conformance/jvm-process-one-test.sh [SCRIPT]       (default: jvm-process-one.sh beside this file)
# The script runs under the shell that runs this test (set SHELL_UNDER_TEST to choose another). It needs a POSIX sh
# and od, mktemp, kill, sleep and setsid (util-linux: a signal to a session's group is a terminal's, and a job a shell
# starts with & would ignore INT); no docker, and it takes a few seconds (printed at the end). It prints PASS or FAIL
# for each check and, last, one OK line; it exits 1 after a FAIL line.
set -u

here=$(cd "$(dirname "$0")" && pwd)
SUT=${1:-$here/jvm-process-one.sh}
[ -f "$SUT" ] || { echo "FAIL: no script $SUT" >&2; exit 1; }
SUT=$(cd "$(dirname "$SUT")" && pwd)/$(basename "$SUT")
command -v setsid > /dev/null || { echo "FAIL: this test needs setsid (util-linux)" >&2; exit 1; }
SHELL_UNDER_TEST=${SHELL_UNDER_TEST:-sh}
PROJECT=testproject
# the longest a script may run in a scenario before it is stopped, and the longest a wait for an event may last
BOUND=60
T=$(mktemp -d)
mkdir -p "$T/bin"
trap 'rm -r "$T" 2> /dev/null' EXIT

# ---- the fake docker ---------------------------------------------------------------------------------------------

cat > "$T/bin/docker" <<'FAKE'
#!/bin/sh
# Containers are the directories of $FAKE_DIR/c: name, labels (one k=v a line), state, exit, creator ("script" for a
# container that a `compose run` made, "foreign" for the others). Logs: calls (every command), touched (an operation
# and the ID it reached), byname (an operation addressed by a name), unknown (a command that is not modelled).
D=$FAKE_DIR
printf '%s\n' "$*" >> "$D/calls"
. "$D/scn"

unknown() { printf '%s\n' "$*" >> "$D/unknown"; echo "fake docker: not modelled: $*" >&2; exit 99; }
newid() { od -An -N32 -tx1 /dev/urandom | tr -d ' \n'; }
name_taken() {
    for d in "$D"/c/*; do
        [ -d "$d" ] || continue
        [ "$(cat "$d/name" 2> /dev/null)" != "$1" ] || return 0
    done
    return 1
}
# cleaning: the script has begun its clean-up (it asks for all its containers, whatever their case)
cleaning() { grep "^ps .*jvm-process-one.run=" "$D/calls" | grep -qv "jvm-process-one.case="; }
# make NAME STATE CREATOR LABELFILE: the container appears whole, at once
make() {
    id=$(newid)
    mkdir "$D/tmp/$id"
    printf '%s\n' "$1" > "$D/tmp/$id/name"
    cat "$4" > "$D/tmp/$id/labels"
    printf '%s\n' "$2" > "$D/tmp/$id/state"
    printf '%s\n' "$3" > "$D/tmp/$id/creator"
    echo 0 > "$D/tmp/$id/exit"
    [ "$3" != foreign ] || printf '%s\n' "$id" >> "$D/foreign"
    mv "$D/tmp/$id" "$D/c/$id"
}
# reach OP REF: ID is the container REF names; an operation by a name is recorded
reach() {
    ID=""
    for d in "$D"/c/*; do
        [ -d "$d" ] || continue
        i=${d##*/}
        if [ "$i" = "$2" ]; then ID=$i; break; fi
        if [ "$(cat "$d/name" 2> /dev/null)" = "$2" ]; then ID=$i; printf '%s %s\n' "$1" "$2" >> "$D/byname"; break; fi
    done
    [ -n "$ID" ] || { echo "Error: No such container: $2" >&2; return 1; }
    printf '%s %s\n' "$1" "$ID" >> "$D/touched"
}
conflict() {
    echo "Conflict. The container name \"/$1\" is already in use. You have to remove (or rename) that container to be able to reuse that name." >&2
    exit 1
}

compose_run() {
    name=""
    entry=""
    detached=""
    lf="$D/tmp/labels-$$"
    : > "$lf"
    while [ "$#" -gt 0 ]; do
        case $1 in
            --no-deps | -T | --rm) ;;
            -d) detached=yes ;;
            --name) name=$2; shift ;;
            --label) printf '%s\n' "$2" >> "$lf"; shift ;;
            -e) shift ;;
            --entrypoint) entry=$2; shift ;;
            -*) unknown compose run "$@" ;;
            *) break ;;
        esac
        shift
    done
    [ -n "$name" ] || unknown compose run without a name
    # the preflight is the one run with the shell as its entry point
    if [ "$entry" = sh ]; then mode=$PF_MODE; phase=pf; else mode=$CASE_MODE; phase=case; fi
    if [ "$mode" = squat ] && ! name_taken "$name"; then
        : > "$D/tmp/none"
        make "$name" running foreign "$D/tmp/none"
        printf '%s\n' "$name" >> "$D/squatted"
    fi
    ! name_taken "$name" || conflict "$name"
    case $mode in
        ok) exit 0 ;;
        fail) echo "Error response from daemon: the daemon refused" >&2; exit 1 ;;
        failafter)
            make "$name" created script "$lf"
            echo "Error response from daemon: cannot start the container" >&2
            exit 1 ;;
        inflight)
            # The creation is on its way to the daemon: it completes there when the client is gone (after a second),
            # or after two seconds, whichever comes first, and the client reports it only when it completes.
            me=$$
            (
                trap '' INT TERM HUP
                : > "$D/daemon-$me"
                i=0
                while [ ! -e "$D/gone-$me" ] && [ "$i" -lt 40 ]; do sleep 0.05; i=$((i + 1)); done
                if [ -e "$D/gone-$me" ]; then sleep 1; fi
                make "$name" created script "$lf"
                : > "$D/made-$me"
            ) > /dev/null 2>&1 &
            i=0
            while [ ! -e "$D/daemon-$me" ] && [ "$i" -lt 200 ]; do sleep 0.02; i=$((i + 1)); done
            trap ': > "$D/gone-$me"; exit 143' TERM
            trap ': > "$D/gone-$me"; exit 130' INT
            trap ': > "$D/gone-$me"; exit 129' HUP
            : > "$D/entered-$phase-$me"
            i=0
            while [ ! -e "$D/made-$me" ] && [ "$i" -lt 200 ]; do sleep 0.05; i=$((i + 1)); done
            [ -e "$D/made-$me" ] || exit 1
            exit 0 ;;
        late)
            # The daemon is so slow that the case gives up first: the container is there a second after the script has
            # begun its clean-up, and the client is still waiting for it. Launches that do not wait just fail.
            [ -z "$detached" ] || exit 1
            : > "$D/daemon-$$"
            i=0
            while ! cleaning && [ "$i" -lt 600 ]; do sleep 0.05; i=$((i + 1)); done
            sleep 1
            make "$name" running script "$lf"
            : > "$D/made-$$"
            exit 0 ;;
        *) unknown compose run mode "$mode" ;;
    esac
}

case "$1" in
    compose)
        [ "$2" = -p ] && [ "$4" = -f ] || unknown "$@"
        sub=$6
        shift 6
        case $sub in
            build) exit 0 ;;
            run) compose_run "$@" ;;
            *) unknown compose "$sub" "$@" ;;
        esac ;;
    ps)
        [ "$2" = -a ] && [ "$3" = --no-trunc ] && [ "$4" = -q ] || unknown "$@"
        shift 4
        : > "$D/tmp/want-$$"
        while [ "$#" -gt 0 ]; do
            [ "$1" = --filter ] && case "$2" in label=*?=*) true ;; *) false ;; esac || unknown ps "$@"
            printf '%s\n' "${2#label=}" >> "$D/tmp/want-$$"
            shift 2
        done
        for d in "$D"/c/*; do
            [ -d "$d" ] || continue
            all=yes
            while IFS= read -r w; do
                grep -qxF -- "$w" "$d/labels" 2> /dev/null || all=no
            done < "$D/tmp/want-$$"
            [ "$all" = no ] || echo "${d##*/}"
        done
        exit 0 ;;
    inspect)
        [ "$2" = -f ] && [ "$#" -eq 4 ] || unknown "$@"
        reach inspect "$4" || exit 1
        case "$3" in
            '{{.State.Running}}') if [ "$(cat "$D/c/$ID/state")" = running ]; then echo true; else echo false; fi ;;
            '{{.State.Status}}') cat "$D/c/$ID/state" ;;
            '{{.State.ExitCode}}') cat "$D/c/$ID/exit" ;;
            *) unknown "$@" ;;
        esac
        exit 0 ;;
    logs)
        [ "$#" -eq 2 ] || [ "$2" = --tail ] || unknown "$@"
        eval "ref=\${$#}"
        reach logs "$ref" || exit 1
        exit 0 ;;
    exec)
        reach exec "$2" || exit 1
        exit 1 ;;
    kill)
        [ "$#" -eq 3 ] || unknown "$@"
        reach kill "$3" || exit 1
        echo exited > "$D/c/$ID/state"
        exit 0 ;;
    stop)
        [ "$#" -eq 4 ] && [ "$2" = -t ] || unknown "$@"
        reach stop "$4" || exit 1
        echo exited > "$D/c/$ID/state"
        exit 0 ;;
    rm)
        [ "$2" = -f ] && [ "$3" = -v ] || unknown "$@"
        shift 3
        rc=0
        for ref in "$@"; do
            if reach rm "$ref"; then rm -r "$D/c/$ID"; else rc=1; fi
        done
        exit $rc ;;
    *) unknown "$@" ;;
esac
FAKE
chmod +x "$T/bin/docker"

# ---- helpers -----------------------------------------------------------------------------------------------------

count_files() { cf_n=0; for cf_f in "$@"; do [ ! -e "$cf_f" ] || cf_n=$((cf_n + 1)); done; echo "$cf_n"; }
# seed ID NAME LABELS: a container of somebody else's, running
seed() {
    mkdir "$D/c/$1"
    printf '%s\n' "$2" > "$D/c/$1/name"
    printf '%s\n' "$3" > "$D/c/$1/labels"
    echo running > "$D/c/$1/state"
    echo foreign > "$D/c/$1/creator"
    echo 0 > "$D/c/$1/exit"
    printf '%s\n' "$1" >> "$D/foreign"
}

cleaning() { grep "^ps .*jvm-process-one.run=" "$D/calls" | grep -qv "jvm-process-one.case="; }

# start NAME PREFLIGHT-MODE CASE-MODE SIGNAL WHEN EXPECTED-STATUS: a store of its own, and the script started in a
# session of its own (so that a signal to the group is a terminal's: it reaches the script and what it started). The
# script's status goes to $D/rc when it ends. SIGNAL (INT, TERM or none) is sent once a creation is in flight in the
# phase WHEN (pf or case).
start() {
    D=$T/$1
    mkdir -p "$D/c" "$D/tmp"
    : > "$D/foreign"
    : > "$D/calls"
    : > "$D/touched"
    : > "$D/byname"
    : > "$D/unknown"
    : > "$D/squatted"
    printf 'PF_MODE=%s\nCASE_MODE=%s\n' "$2" "$3" > "$D/scn"
    printf '%s\n' "$4" > "$D/sig"
    printf '%s\n' "$5" > "$D/when"
    printf '%s\n' "$6" > "$D/expect"
    seed a0000000000000000000000000000000000000000000000000000000000000001 "$PROJECT-process-one-1-27-idle-term" ""
    seed a0000000000000000000000000000000000000000000000000000000000000002 "$PROJECT-process-one-1-preflight" ""
    seed a0000000000000000000000000000000000000000000000000000000000000003 gitea ""
    seed a0000000000000000000000000000000000000000000000000000000000000004 "$PROJECT-process-one-0123456789abcdef01234567-27-idle-term" \
        "build.caravanserai.jvm-process-one.run=0123456789abcdef01234567
build.caravanserai.jvm-process-one.case=27-idle-term"
    # The wrapper keeps the status; its handlers (not ignores) leave the script the default of every signal.
    PATH="$T/bin:$PATH" FAKE_DIR="$D" JVM_PROCESS_ONE_LAUNCH_SECONDS=3 setsid -f "$SHELL_UNDER_TEST" -c \
        'echo $$ > "$1/gid"; date +%s > "$1/t0"; trap : HUP INT TERM; "$4" "$2" "$3" > "$1/out" 2>&1; echo $? > "$1/rc"; date +%s > "$1/t1"' \
        wrapper "$D" "$SUT" "$PROJECT" "$SHELL_UNDER_TEST"
}

# await: until every script has ended, sending each its signal when its creation is in flight; a script that has not
# ended within the bound is stopped (TERM) and the scenario fails
await() {
    n=$((BOUND * 20))
    while [ "$n" -gt 0 ]; do
        pending=0
        for name in $NAMES; do
            D=$T/$name
            [ ! -e "$D/rc" ] || continue
            pending=$((pending + 1))
            sig=$(cat "$D/sig")
            if [ "$sig" != none ] && [ ! -e "$D/signalled" ] && [ -s "$D/gid" ] \
                && [ "$(count_files "$D"/entered-"$(cat "$D/when")"-*)" -ge 1 ]; then
                : > "$D/signalled"
                kill -s "$sig" -- "-$(cat "$D/gid")"
            fi
            case $name in
                *-twice)
                    if [ -e "$D/signalled" ] && [ ! -e "$D/again" ] && cleaning; then
                        : > "$D/again"
                        kill -s "$sig" -- "-$(cat "$D/gid")"
                    fi ;;
            esac
        done
        [ "$pending" -gt 0 ] || return 0
        sleep 0.05
        n=$((n - 1))
    done
    for name in $NAMES; do
        D=$T/$name
        [ -e "$D/rc" ] || { : > "$D/timeout"; kill -s TERM -- "-$(cat "$D/gid")" 2> /dev/null || true; }
    done
    n=200
    while [ "$n" -gt 0 ]; do
        pending=0
        for name in $NAMES; do [ -e "$T/$name/rc" ] || pending=$((pending + 1)); done
        [ "$pending" -gt 0 ] || return 0
        sleep 0.05
        n=$((n - 1))
    done
}

verdict() { if [ "$2" = yes ]; then echo "PASS $name: $1" >> "$R"; else echo "FAIL $name: $1" >> "$R"; failed=1; fi; }

# verify NAME: the checks of a scenario, in $T/NAME.res
verify() {
    name=$1
    D=$T/$name
    R=$T/$name.res
    : > "$R"
    failed=0
    expect=$(cat "$D/expect")
    rc=$(cat "$D/rc" 2> /dev/null || echo none)
    [ ! -e "$D/timeout" ] && t=yes || t=no
    verdict "the script ended by itself within $BOUND s (it took $(($(cat "$D/t1" 2> /dev/null || echo 0) - $(cat "$D/t0" 2> /dev/null || echo 0))) s)" "$t"
    [ "$rc" = "$expect" ] && t=yes || t=no
    verdict "the script's own exit status is $expect (it was $rc)" "$t"
    [ ! -s "$D/unknown" ] && t=yes || t=no
    verdict "the script asked nothing the fake does not model ($(head -n 1 "$D/unknown"))" "$t"
    [ ! -s "$D/byname" ] && t=yes || t=no
    verdict "no command addressed a container by its name ($(head -n 1 "$D/byname"))" "$t"
    t=yes
    for id in $(cat "$D/foreign"); do
        [ -d "$D/c/$id" ] || { t="no (container $id was removed)"; break; }
        [ "$(cat "$D/c/$id/state")" = running ] || { t="no (container $id was stopped)"; break; }
        if grep -q -- "$id" "$D/touched"; then t="no ($(grep -- "$id" "$D/touched" | head -n 1) on a container of somebody else's)"; break; fi
    done
    verdict "the containers of somebody else's ($(wc -l < "$D/foreign" | tr -d ' ') of them, seeded and made by the fake) are untouched" "$t"
    t=yes
    for d in "$D"/c/*; do
        [ -d "$d" ] || continue
        [ "$(cat "$d/creator")" = foreign ] || { t="no (a container the script made is left: $(cat "$d/name"))"; break; }
    done
    verdict "nothing the script made is left" "$t"
    t=yes
    for d in "$D"/c/*; do
        [ -d "$d" ] || continue
        ! grep -q '^build.caravanserai.jvm-process-one.run=' "$d/labels" || [ "$(cat "$d/creator")" = foreign ] || { t=no; break; }
    done
    verdict "no container with this run's label is left" "$t"
    case $name in
        *name-taken)
            [ -s "$D/squatted" ] && t=yes || t=no
            verdict "the name the script asked for was taken (as the scenario intends)" "$t" ;;
        cases-launch-fail)
            grep -q '^FAIL' "$D/out" && t=yes || t=no
            verdict "a failing case is reported on standard output" "$t" ;;
    esac
    case $name in
        int-* | term-* | hup-*)
            [ "$(count_files "$D"/entered-*)" -ge 1 ] && t=yes || t=no
            verdict "a creation was in flight when the signal came ($(count_files "$D"/entered-*) of them)" "$t"
            [ -e "$D/signalled" ] && t=yes || t=no
            case $name in *-twice) [ -e "$D/again" ] || t=no ;; esac
            verdict "the signal was sent" "$t" ;;
    esac
    if [ "$failed" -ne 0 ]; then
        echo "---- $name: the script's last output" >> "$R"
        tail -n 12 "$D/out" >> "$R"
        echo "---- $name: the first commands that reached a container" >> "$R"
        head -n 12 "$D/touched" >> "$R"
    fi
}

# ---- run ---------------------------------------------------------------------------------------------------------

started=$(date +%s)
NAMES="preflight-name-taken case-name-taken preflight-launch-fails cases-launch-fail preflight-fails-after cases-fail-after int-preflight term-preflight int-cases term-cases late-creation hup-cases int-twice term-twice"
start preflight-name-taken squat ok none - 1
start case-name-taken ok squat none - 1
start preflight-launch-fails fail ok none - 1
start cases-launch-fail ok fail none - 1
start preflight-fails-after failafter ok none - 1
start cases-fail-after ok failafter none - 1
start int-preflight inflight ok INT pf 130
start term-preflight inflight ok TERM pf 143
start int-cases ok inflight INT case 130
start term-cases ok inflight TERM case 143
start late-creation ok late none - 1
start hup-cases ok inflight HUP case 129
start int-twice ok inflight INT case 130
start term-twice ok inflight TERM case 143
await
# A creation that was in flight completes in the daemon on its own time (a client that the signal reached early has no
# entry of its own, a daemon always has one): wait for each, bounded.
n=$((BOUND * 20))
while [ "$n" -gt 0 ]; do
    pending=0
    for name in $NAMES; do
        [ "$(count_files "$T/$name"/daemon-*)" -eq "$(count_files "$T/$name"/made-*)" ] || pending=1
    done
    [ "$pending" -eq 0 ] && break
    sleep 0.05
    n=$((n - 1))
done

fails=0
for name in $NAMES; do
    verify "$name"
    cat "$T/$name.res"
    fails=$((fails + $(grep -c '^FAIL' "$T/$name.res")))
done
took=$(($(date +%s) - started))
echo "all scenarios took $took s"
if [ "$fails" -ne 0 ]; then
    echo "FAIL: $fails check(s) of the clean-up of jvm-process-one.sh failed" >&2
    exit 1
fi
echo "OK: jvm-process-one.sh addressed and removed only the containers of its own invocation, in every scenario above ($took s)"
