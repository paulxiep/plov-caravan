#!/bin/sh
# The JVM SDK as process 1 of a real container: the exit status of the ways a stop and `main` can end the process.
#
# A container's process 1 is the first process of its PID namespace, and the kernel treats it apart: a signal it has
# no handler for is ignored, not acted on, so a stop that works for an ordinary process can leave process 1 running
# until it is killed. The SDK's own handlers, drain and exit statuses are therefore checked as the container runtime
# sees them, with `java` itself as process 1 of a container that has no capability, no network and no init, signalled
# by `docker kill` and `docker stop`, and its status read from `docker inspect`. Nothing in Compose can read that
# status (a service sees only 0 or not 0, and no service has the Docker socket), so this runs on the host, driving
# the docker CLI only, as assert-teardown.sh does; no process in any container can reach the Docker daemon.
#
# Usage: sh conformance/jvm-process-one.sh [compose-project]        (default caravan-dev)
#
# Run it after `docker compose -p <project> -f compose.dev.yaml run --build --rm verify` and before `down`: the
# classes and the runtime jar it starts are those that the verification's jvm_drivers volume holds. It builds the
# service `jvm-process-one` (from the layers the verification built, so nothing is compiled again) and starts each
# case as a container of the project. It needs a POSIX sh and the docker CLI; it runs from Git Bash on Windows,
# Linux and macOS.
#
# What the run made is what carries its label, and nothing else. Each invocation draws a random value (96 bits) and
# creates every container, the preflight's and each case's, with two labels: `build.caravanserai.jvm-process-one.run`
# with that value and `build.caravanserai.jvm-process-one.case` with the case it is. The container's name has the
# value in it for people to read, and is never used to address a container: after a launch the case looks up the one
# container that has both labels and uses its full ID for everything it asks Docker, and a launch that failed has no ID
# and so nothing to signal or remove. When the run ends, whether it passed, failed or was interrupted (the status it
# ends with is kept), it removes the containers that carry its label: the cases are told to stop, the containers go,
# the cases end, and the containers go again. A run that was interrupted then looks again for a few seconds, because
# a creation that the client had already sent can still complete in the daemon after the client is gone. A docker
# that fails while it does so is reported with the IDs that may be left (or with the label to look for when they could
# not be listed). Another signal meanwhile does not cut it short, and a client still waiting for its container when
# its case gave up is waited for, for at most 2 minutes. A container of the same name that somebody else made is
# never read, signalled or removed.
#
# Cases, on the JDK 27 and the JDK 17 of the image, side by side (each case has its own container and so its own
# loopback; a check that waits for an event waits for the event, and every wait has a bound). Each case checks the
# exit status and what it lists here, and nothing else:
#   idle-term, idle-int   the JVM is process 1 (read from inside) and its effective and bounding capability sets are
#                         empty; a stop signal with nothing in flight ends it with status 0
#   stop                  `docker stop` ends it with 0, well inside its grace period
#   held-term             a call held in the provider while TERM arrives: health says draining (503), the call is
#                         then released and answered 200, and the exit status is 0
#   term-term, term-int, int-term, int-int
#                         a second signal, sent once the drain is seen (health 503) with the call still held, ends
#                         the process at once, within 5 s with the call never released: 143 for a second TERM, 130 for a
#                         second INT
#   main-fails            under `main+serve:` main is entered and then fails: 1, and standard error has the line
#                         `caravan-rpc: main failed: ` with the failure
#   main-returns          under `main+serve:` the server answers health 200 while main runs; main returning ends the
#                         process with 0, with no failure of main on standard error
#   main-term             under `main+serve:` TERM interrupts a waited-for main, which sees that the process is
#                         stopping and takes 1 s more, for which the process waits; the status is 0, with no failure of main
#                         on standard error
#   closes-term           under `main+serve:` the before-ready hook closes the role's server through its handle and
#                         main is entered and goes on: the listener refuses connections, the process is still running
#                         and main is not interrupted; a TERM then interrupts main (after the TERM was announced to the
#                         process, not before), which sees that the process is stopping, and the status is 0, with no
#                         failure of main on standard error
#   cleanup-fails         under `main+serve:` the clean-up of a waited-for main fails when TERM interrupts it: the
#                         clean-up ran, the status is 1, standard error has the line `caravan-rpc: main failed: ` once
#                         and names the clean-up's failure
#   shutdown-term         a TERM while an application shutdown hook runs (the first TERM began the exit and the hook
#                         has begun) ends the process at once, within 5 s, with 143, the hook not having ended
#   xrs                   with -Xrs the SDK refuses to run: 2, exactly one line `caravan-rpc: refused:
#                         signals-unavailable: Conformance` on standard error and nothing on standard output
#   no-handler            control: a process 1 with no handler ignores TERM and needs KILL (137)
#   check                 control: a wrong expected status is reported as a failure by the check the cases use
#
# It prints PASS or FAIL for each check and, last, one OK line; it exits 1 after a FAIL line, and 1 when the
# volume or the files it needs are missing.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(dirname "$here")
project="${1:-caravan-dev}"
SERVICE=jvm-process-one
PORT=18095
TOKEN=process-one-secret
# Where the verification left the classes and the runtime jar, inside the service.
DRIVERS=/jvm-drivers
CP="$DRIVERS/classes:$DRIVERS/caravan-rpc-0.1.0.jar"
GRACE=30
# How long a launch may take, in seconds.
LAUNCH=${JVM_PROCESS_ONE_LAUNCH_SECONDS:-60}

# No path in an argument is a host path: Git Bash must not turn /opt/... into a Windows path.
MSYS_NO_PATHCONV=1
MSYS2_ARG_CONV_EXCL='*'
export MSYS_NO_PATHCONV MSYS2_ARG_CONV_EXCL

cd "$root"
# The value of this invocation, and the two labels every container of it carries.
RUN=$(od -An -N12 -tx1 /dev/urandom | tr -d ' \n')
case "$RUN" in
    ????????????????????????) ;;
    *) echo "FAIL: no random value could be read from /dev/urandom" >&2; exit 1 ;;
esac
LABEL_RUN=build.caravanserai.jvm-process-one.run
LABEL_CASE=build.caravanserai.jvm-process-one.case
W=$(mktemp -d)
mkdir -p "$W/out"
JOBS=""
INTERRUPTED=""

dc() { docker compose -p "$project" -f compose.dev.yaml "$@"; }

# The full IDs of the containers of this invocation, one to a line: the label is the only thing that says what is ours.
owned_ids() { docker ps -a --no-trunc -q --filter "label=$LABEL_RUN=$RUN"; }

# The containers that carry this run's label, and no other, are removed when it ends, with the status it ends with.
# The file $W/stop tells every case to stop at its next wait and start nothing more; the containers go, the cases end,
# and a second removal catches a container whose creation was already on its way to the daemon. A run that was
# interrupted looks again for a few seconds more (a creation sent before the client went can still complete). When
# docker fails, or a container is still there at the end, the IDs that may be left are said on standard error.
remove_owned() {
    ids=$(owned_ids 2> /dev/null) || return 0
    [ -n "$ids" ] || return 0
    # shellcheck disable=SC2086
    docker rm -f -v $ids > /dev/null 2>&1 || true
}
# clients_left: a client that a case started in the background and did not see end is still running
clients_left() {
    for f in "$W"/*/client; do
        [ -e "$f" ] || continue
        [ -e "${f%client}launch.rc" ] || ! kill -0 "$(cat "$f")" 2> /dev/null || return 0
    done
    return 1
}
cleanup() {
    status=$?
    # A second signal, a second Ctrl-C for example, does not cut this short: every wait in it has a bound.
    trap - EXIT
    trap "" HUP INT TERM
    : > "$W/stop"
    remove_owned
    for job in $JOBS; do wait "$job" > /dev/null 2>&1 || true; done
    remove_owned
    # A client that outlived its case still waits for the daemon to create its container, or for that container to end.
    end=$(($(date +%s) + 120))
    while clients_left && [ "$(date +%s)" -lt "$end" ]; do
        remove_owned
        sleep 0.3
    done
    remove_owned
    if [ -n "$INTERRUPTED" ]; then
        n=10
        while [ "$n" -gt 0 ]; do
            sleep 0.3
            remove_owned
            n=$((n - 1))
        done
    fi
    if left=$(owned_ids 2> /dev/null); then
        if [ -n "$left" ]; then
            echo "caravan: containers of this run may be left, remove them with docker rm -f -v: $(printf '%s' "$left" | tr '\n' ' ')" >&2
        fi
    else
        echo "caravan: the containers of this run could not be listed; any that are left carry the label $LABEL_RUN=$RUN (docker ps -a --filter label=$LABEL_RUN=$RUN)" >&2
    fi
    rm -rf "$W"
    exit "$status"
}
trap cleanup EXIT
trap 'INTERRUPTED=1; exit 129' HUP
trap 'INTERRUPTED=1; exit 130' INT
trap 'INTERRUPTED=1; exit 143' TERM

# ---- waiting: every wait is a poll with a bound, in seconds --------------------------------------------------------

# until_ok SECONDS COMMAND...: the command succeeds within the bound (a wall-clock bound, polled about three times a
# second, the command tried once at least); a run that is being interrupted ends the case at once
until_ok() {
    limit=$(($(date +%s) + $1))
    shift
    while :; do
        [ ! -e "$W/stop" ] || exit 3
        "$@" && return 0
        [ "$(date +%s)" -lt "$limit" ] || return 1
        sleep 0.3
    done
}
any_file() { for f in "$@"; do [ ! -e "$f" ] || return 0; done; return 1; }

# ---- inside a case: JDK, CASE, the container's name C (for people), its ID CID, the case's folder G -----------------

# find_container: CID is the ID of the one container that carries this run's label and this case's; empty and failing
# when there is none yet, a failure of the case when there is more than one
find_container() {
    found=$(docker ps -a --no-trunc -q --filter "label=$LABEL_RUN=$RUN" --filter "label=$LABEL_CASE=$JDK-$CASE" 2> /dev/null) || found=""
    case "$found" in
        "") CID=""; return 1 ;;
        *[!0-9a-f]*) die "the containers of this case could not be told apart: $found" ;;
    esac
    CID=$found
}

check() {
    # check NAME GOT EXPECTED
    if [ "$2" = "$3" ]; then echo "PASS $JDK $1: $2"; else echo "FAIL $JDK $1: got $2, expected $3"; fi
}
die() { echo "FAIL $JDK $CASE: $*"; exit 3; }
yesno() { if "$@"; then echo yes; else echo no; fi; }

running() { [ "$(docker inspect -f '{{.State.Running}}' "$CID" 2> /dev/null)" = true ]; }
# started: the container has been started (it is running, or it ran and ended); a container that was created and not
# started is not
started() { s=$(docker inspect -f '{{.State.Status}}' "$CID" 2> /dev/null); [ -n "$s" ] && [ "$s" != created ]; }
stopped() { [ "$(docker inspect -f '{{.State.Running}}' "$CID" 2> /dev/null)" = false ]; }
# The container's standard output is what its events are written to, its standard error the SDK's log.
logged() { docker logs "$CID" 2> /dev/null | grep -q -- "$1"; }
# count_out PATTERN, count_err PATTERN: how many lines of standard output, of standard error, match
count_out() { docker logs "$CID" 2> /dev/null | grep -c -e "$1" || true; }
count_err() { docker logs "$CID" 2>&1 > /dev/null | grep -c -e "$1" || true; }
# line_out PATTERN: the number of the first line of standard output that matches, empty when none does
line_out() { docker logs "$CID" 2> /dev/null | grep -n -e "$1" | head -n 1 | cut -d: -f1; }

# wait_exit SECONDS: the container ended; its exit status is STATUS
wait_exit() {
    until_ok "$1" stopped || die "the container did not end within $1 s; its last output: $(docker logs --tail 4 "$CID" 2>&1 | tr '\n' ' ')"
    STATUS=$(docker inspect -f '{{.State.ExitCode}}' "$CID")
}
# watch_end: from now on the daemon's own times of this container's signals and of its end go to $G/events. They are
# what "at once" is measured by: the docker client's calls take seconds on a busy machine, and say nothing of the process.
watch_end() {
    now=$(date +%s)
    docker events --since "$((now - 60))" --until "$((now + 120))" --filter "container=$CID" --filter event=kill --filter event=die \
        --format '{{.TimeNano}} {{.Action}}' > "$G/events" 2> /dev/null &
    EVENTS=$!
}
# ended_at_once LABEL WHICH: the container, which has ended, did so within 5 s of its signal, the first or the last
ended_at_once() {
    until_ok 30 grep -q ' die$' "$G/events" || die "the daemon did not say when the container ended"
    kill "$EVENTS" 2> /dev/null || true
    EVENTS=""
    if [ "$2" = first ]; then sent=$(grep ' kill$' "$G/events" | head -n 1); else sent=$(grep ' kill$' "$G/events" | tail -n 1); fi
    [ -n "$sent" ] || die "the daemon did not say when the container was signalled"
    ended=$(grep ' die$' "$G/events" | head -n 1)
    took=$(((${ended%% *} - ${sent%% *}) / 1000000))
    if [ "$took" -le 5000 ]; then well=yes; else well=no; fi
    check "$1 (took $took ms)" "$well" yes
}
# ends_at_once LABEL SIGNAL: the signal is sent and the container ends within 5 s of it; its exit status is STATUS
ends_at_once() {
    watch_end
    signal "$2"
    wait_exit 30
    ended_at_once "$1: ended within 5 s of the second signal" last
}
# signal NAME: as `docker kill` does, to process 1
signal() { docker kill --signal="$1" "$CID" > /dev/null; }
# probe ARGS...: the probe, inside the container, beside the JVM
probe() { docker exec "$CID" "/opt/jdk$JDK/bin/java" -classpath "$DRIVERS/classes" conformance.driver.ProcessOneProbe "$@"; }

# launch CLASS [ARGS...]: the JVM of JDK $JDK as process 1, with the options $JOPTS, the settings $ENVS and, when $FEED
# names a function, the lines it writes on standard input (which stays open until it returns)
launch() {
    cls=$1
    shift
    [ ! -e "$W/stop" ] || exit 3
    CID=""
    if [ -z "${FEED:-}" ]; then
        # shellcheck disable=SC2086
        dc run --no-deps -d --name "$C" --label "$LABEL_RUN=$RUN" --label "$LABEL_CASE=$JDK-$CASE" ${ENVS:-} \
            --entrypoint "/opt/jdk$JDK/bin/java" "$SERVICE" \
            ${JOPTS:-} -classpath "$CP" "$cls" "$@" > "$G/launch.log" 2>&1 || die "the container did not start: $(cat "$G/launch.log")"
        find_container || die "the launch made no container that carries the labels of this case: $(cat "$G/launch.log")"
    else
        # The client runs for as long as the container does; the file launch.rc says that it ended, and with what
        # (the feeder may go on after it).
        # shellcheck disable=SC2086
        ( "$FEED" ) | {
            rc=0
            dc run --no-deps -T --name "$C" --label "$LABEL_RUN=$RUN" --label "$LABEL_CASE=$JDK-$CASE" ${ENVS:-} \
                --entrypoint "/opt/jdk$JDK/bin/java" "$SERVICE" \
                ${JOPTS:-} -classpath "$CP" "$cls" "$@" > "$G/launch.log" 2>&1 || rc=$?
            echo "$rc" > "$G/launch.rc"
        } &
        FEEDJOB=$!
        echo "$FEEDJOB" > "$G/client"
        until_ok "$LAUNCH" created || die "the container did not start: $(cat "$G/launch.log")"
    fi
    until_ok "$LAUNCH" started_or_failed || die "the container did not start running"
}
# created: the container of a launch whose client is still running exists; one whose client has ended without making it
# never will
created() {
    find_container && return 0
    [ -e "$G/launch.rc" ] || return 1
    find_container || die "the container did not start (the client ended with status $(cat "$G/launch.rc")): $(cat "$G/launch.log")"
}
# started_or_failed: the container has been started; a launch whose client ended while the container is still not
# started (it was created and the start failed) fails the case, and waiting longer would not change that
started_or_failed() {
    started && return 0
    [ ! -e "$G/launch.rc" ] || die "the container was created and not started (the client ended with status $(cat "$G/launch.rc")): $(cat "$G/launch.log")"
    return 1
}
settle() {
    # the case is over: a feeder still waiting for it ends, and the container's own client with it
    : > "$G/end"
    if [ -n "${FEEDJOB:-}" ]; then wait "$FEEDJOB" || true; fi
}

SERVER_ENV="-e CARAVAN_RPC_BIND_ADDR=127.0.0.1:$PORT -e CARAVAN_RPC_SHARED_SECRET=$TOKEN"
RUN_ENV="-e CARAVAN_RPC_ROLE=main+serve:Conformance $SERVER_ENV"
ready() { [ "$(probe ready "$PORT")" = READY ] || die "the server never answered health 200"; }
# drained: the health answer is 503, the drain's own state
drained() { check "$1: health says draining" "$(probe drained "$PORT")" DRAINED; }
main_entered() { until_ok 30 logged '"event":"main-entered"' || die "main was never entered"; }

# identity: the JVM is process 1, from inside, with no capability
identity() {
    cmdline=$(docker exec "$CID" cat /proc/1/cmdline | tr '\0' ' ')
    check "process 1 is the JVM of this JDK" "${cmdline%% *}" "/opt/jdk$JDK/bin/java"
    case "$cmdline" in *" conformance.driver.Server "*) found=yes ;; *) found=no ;; esac
    check "process 1 runs the conformance server" "$found" yes
    status1=$(docker exec "$CID" cat /proc/1/status)
    check "process 1 has no effective capability (CapEff)" "$(printf '%s\n' "$status1" | sed -n 's/^CapEff:[[:space:]]*//p')" 0000000000000000
    check "process 1 has no bounding capability (CapBnd)" "$(printf '%s\n' "$status1" | sed -n 's/^CapBnd:[[:space:]]*//p')" 0000000000000000
}

# ---- the cases ---------------------------------------------------------------------------------------------------

case_idle_term() {
    ENVS=$SERVER_ENV launch conformance.driver.Server
    ready
    echo "  $(docker exec "$CID" "/opt/jdk$JDK/bin/java" -version 2>&1 | head -1)"
    identity
    signal TERM
    wait_exit 30
    check "idle, TERM: exit status" "$STATUS" 0
}
case_idle_int() {
    ENVS=$SERVER_ENV launch conformance.driver.Server
    ready
    signal INT
    wait_exit 30
    check "idle, INT: exit status" "$STATUS" 0
}
case_stop() {
    ENVS=$SERVER_ENV launch conformance.driver.Server
    ready
    watch_end
    docker stop -t "$GRACE" "$CID" > /dev/null
    stopped || die "docker stop left the container running"
    STATUS=$(docker inspect -f '{{.State.ExitCode}}' "$CID")
    check "docker stop: exit status" "$STATUS" 0
    ended_at_once "docker stop: ended within 5 s of the signal, well inside its $GRACE s grace period" first
}

# The held call: the start-up fixture serves, holds async_echo("held") until it is released, and takes its controls on
# standard input; the call is sent from inside the container and is seen entering the provider before anything else.
feed_held() {
    printf 'release-ready\n'
    until_ok 120 any_file "$G/release-held" "$G/end" || return 0
    [ ! -e "$G/release-held" ] || printf 'release-held\n'
    until_ok 120 any_file "$G/end" || true
}
held_up() {
    FEED=feed_held ENVS=$SERVER_ENV launch conformance.driver.StartupFixture --entry serve
    ready
    probe held "$PORT" "$TOKEN" > "$G/held.out" 2>&1 &
    until_ok 30 logged '"call-entered"' || die "the held call never reached the provider"
}
held_answer() {
    until_ok 30 grep -q '^HELD' "$G/held.out" || die "the held call was not answered: $(cat "$G/held.out")"
    sed -n 's/^HELD \([a-z0-9]*\).*/\1/p' "$G/held.out"
}
case_held_term() {
    held_up
    signal TERM
    drained "held call, TERM"
    : > "$G/release-held"
    check "held call, TERM: the call's answer" "$(held_answer)" 200
    wait_exit 30
    check "held call, TERM: exit status" "$STATUS" 0
    settle
}
# twice FIRST SECOND STATUS: the second signal, sent once the drain is seen, ends the process
twice() {
    held_up
    signal "$1"
    drained "$1 then $2"
    ends_at_once "$1 then $2" "$2"
    check "$1 then $2 during a held call: exit status" "$STATUS" "$3"
    settle
}
case_term_term() { twice TERM TERM 143; }
case_term_int() { twice TERM INT 130; }
case_int_term() { twice INT TERM 143; }
case_int_int() { twice INT INT 130; }

# What a case sends to the process on standard input, a line once the file $G/send-<line> exists, each at most once.
feed_controls() {
    n=600
    while [ "$n" -gt 0 ] && [ -d "$G" ] && [ ! -e "$G/end" ] && [ ! -e "$W/stop" ]; do
        for line in main-return before-term; do
            if [ -e "$G/send-$line" ] && [ ! -e "$G/sent-$line" ]; then
                : > "$G/sent-$line"
                printf '%s\n' "$line"
            fi
        done
        sleep 0.2
        n=$((n - 1))
    done
}
# send LINE: the process takes the control line, and says so (the control event) before this returns
send() {
    : > "$G/send-$1"
    until_ok 30 logged "\"event\":\"control\",\"name\":\"$1\"" || die "the process never took the control $1"
}
feed_raise() {
    printf 'release-ready\nmain-raise\n'
    until_ok 120 any_file "$G/end" || true
}
# no_failure_of_main: nothing of the SDK's report of a failed main is on standard error
no_failure_of_main() { check "$1: no failure of main on standard error" "$(count_err '^caravan-rpc: main failed: ')" 0; }

case_main_fails() {
    FEED=feed_raise ENVS="$RUN_ENV" launch conformance.driver.StartupFixture --entry run
    wait_exit 30
    check "main+serve: a failing main: main was entered" "$(count_out '"event":"main-entered"')" 1
    check "main+serve: a failing main: exit status" "$STATUS" 1
    check "main+serve: a failing main: standard error says so, once" \
        "$(count_err '^caravan-rpc: main failed: java.lang.IllegalStateException: main raised as the driver asked$')" 1
    settle
}
case_main_returns() {
    FEED=feed_controls ENVS="$RUN_ENV" launch conformance.driver.ProcessOneFixture return
    main_entered
    ready
    check "main+serve: main runs: the process is running" "$(yesno running)" yes
    send main-return
    wait_exit 30
    check "main+serve: main returning: main said it returned" "$(count_out '"event":"main-returned"')" 1
    check "main+serve: main returning: exit status" "$STATUS" 0
    no_failure_of_main "main+serve: main returning"
    settle
}
case_main_term() {
    ENVS="$RUN_ENV" launch conformance.driver.ProcessOneFixture interrupt
    main_entered
    ready
    signal TERM
    wait_exit 30
    check "main+serve: TERM: main saw the interruption, with the process stopping" \
        "$(count_out '"event":"main-interrupted","stopping":true')" 1
    check "main+serve: TERM: the process waited for main to go on and end" "$(count_out '"event":"main-ended"')" 1
    check "main+serve: TERM: exit status" "$STATUS" 0
    no_failure_of_main "main+serve: TERM"
}
# The hook closes the role's server and main goes on: the process runs on until a stop signal comes, and the
# interruption of main comes after the harness said that TERM is about to be sent (the control before-term), not before.
case_closes_term() {
    FEED=feed_controls ENVS="$RUN_ENV" launch conformance.driver.ProcessOneFixture closes
    until_ok 30 logged '"event":"main-continues"' ||
        die "main did not go on after the hook closed its server (the container is $(if running; then echo running; else echo ended; fi))"
    check "main+serve: the hook closed the server from code: it says so, not ready" "$(count_out '"event":"hook-closed","ready":false')" 1
    check "main+serve: the closed server's listener refuses connections" "$(probe refused "$PORT")" REFUSED
    check "main+serve: the server closed from code: the process is still running" "$(yesno running)" yes
    check "main+serve: the server closed from code: main is not interrupted" "$(count_out '"event":"main-interrupted"')" 0
    send before-term
    signal TERM
    wait_exit 30
    before=$(line_out '"event":"control","name":"before-term"')
    after=$(line_out '"event":"main-interrupted"')
    if [ -n "$before" ] && [ -n "$after" ] && [ "$after" -gt "$before" ]; then order=yes; else order="no (control line ${before:-none}, interruption line ${after:-none})"; fi
    check "main+serve: the interruption of main came after the TERM was announced" "$order" yes
    check "main+serve: after the server closed from code, TERM: main saw the interruption, with the process stopping" \
        "$(count_out '"event":"main-interrupted","stopping":true')" 1
    check "main+serve: after the server closed from code, TERM: exit status" "$STATUS" 0
    no_failure_of_main "main+serve: after the server closed from code, TERM"
    settle
}
case_cleanup_fails() {
    ENVS="$RUN_ENV" launch conformance.driver.ProcessOneFixture cleanup-fails
    main_entered
    ready
    signal TERM
    wait_exit 30
    check "main+serve: a clean-up failing after TERM: the clean-up ran" "$(count_out '"event":"cleanup-ran"')" 1
    check "main+serve: a clean-up failing after TERM: exit status" "$STATUS" 1
    check "main+serve: a clean-up failing after TERM: standard error says main failed, once" "$(count_err '^caravan-rpc: main failed: ')" 1
    check "main+serve: a clean-up failing after TERM: standard error names the clean-up's failure" \
        "$(yesno test "$(count_err 'IllegalStateException: clean-up failed after the stop')" -ge 1)" yes
}
case_shutdown_term() {
    ENVS=$SERVER_ENV launch conformance.driver.ProcessOneFixture shutdown
    ready
    signal TERM
    until_ok 30 logged '"event":"hook-begun"' || die "the application's shutdown hook never began"
    check "TERM during a shutdown hook: the hook holds the exit, the process is still running" "$(yesno running)" yes
    ends_at_once "TERM during a shutdown hook" TERM
    check "TERM during a shutdown hook: exit status" "$STATUS" 143
    check "TERM during a shutdown hook: the hook began and did not end" "$(count_out '"event":"hook-begun"')/$(count_out '"event":"hook-ended"')" 1/0
}
case_xrs() {
    JOPTS=-Xrs ENVS=$SERVER_ENV launch conformance.driver.Server
    wait_exit 30
    docker logs "$CID" > "$G/stdout" 2> "$G/stderr"
    check "-Xrs: exit status" "$STATUS" 2
    check "-Xrs: standard error, exactly" "$(cat "$G/stderr")" "caravan-rpc: refused: signals-unavailable: Conformance"
    check "-Xrs: lines on standard error" "$(wc -l < "$G/stderr" | tr -d ' ')" 1
    check "-Xrs: bytes on standard output" "$(wc -c < "$G/stdout" | tr -d ' ')" 0
}
case_no_handler() {
    JOPTS=-Xrs launch conformance.driver.ProcessOneProbe sleep
    until_ok 30 logged SLEEPING || die "the process without a handler never started"
    signal TERM
    sleep 2
    running || die "process 1 without a handler died of TERM"
    echo "PASS $JDK control: process 1 without a handler ignored TERM and was still running 2 s later"
    signal KILL
    wait_exit 30
    check "control: process 1 without a handler needs KILL: exit status" "$STATUS" 137
}

# ---- run ---------------------------------------------------------------------------------------------------------

# The cases of one lane run one after the other; the lanes, six for each JDK, run side by side.
LANES="idle-term,idle-int,xrs,no-handler held-term,term-term stop,int-term,int-int main-fails,main-returns,main-term closes-term,shutdown-term term-int,cleanup-fails"
JDKS="27 17"
CASES=""
for lane in $LANES; do CASES="$CASES $(printf '%s' "$lane" | tr , ' ')"; done

# run_case JDK NAME: one case in a subshell of its own, its lines and the seconds it took in its own file
run_case() {
    (
        JDK=$1
        CASE=$2
        C="${project}-process-one-$RUN-$JDK-$CASE"
        CID=""
        G="$W/$JDK-$CASE"
        mkdir -p "$G"
        FEED=""
        EVENTS=""
        began=$(date +%s)
        # a case that stops on a failing command, not through die, still says so; whatever feeds it ends with it
        trap 'rc=$?; : > "$G/end"; [ -z "$EVENTS" ] || kill "$EVENTS" 2> /dev/null; [ "$rc" -eq 0 ] || [ "$rc" -eq 3 ] || echo "FAIL $JDK $CASE: the case stopped early (status $rc)"; echo "  $CASE took $(($(date +%s) - began)) s"' EXIT
        "case_$(printf '%s' "$CASE" | tr - _)"
    ) > "$W/out/$1-$2" 2>&1
}

# The image of the service is built from the layers the verification left (a cache hit); the volume must hold what
# the verification compiled.
if ! dc build "$SERVICE" > "$W/build.log" 2>&1; then
    cat "$W/build.log" >&2
    echo "FAIL: the service $SERVICE did not build" >&2
    exit 1
fi
C="${project}-process-one-$RUN-preflight"
rc=0
dc run --no-deps --rm -T --name "$C" --label "$LABEL_RUN=$RUN" --label "$LABEL_CASE=preflight" --entrypoint sh "$SERVICE" -c \
    "for f in caravan-rpc-0.1.0.jar classes/conformance/driver/Server.class classes/conformance/driver/StartupFixture.class classes/conformance/driver/ProcessOneProbe.class classes/conformance/driver/ProcessOneFixture.class; do test -s $DRIVERS/\$f || exit 42; done" \
    > "$W/preflight.log" 2>&1 || rc=$?
if [ "$rc" -eq 42 ]; then
    echo "FAIL: the volume jvm_drivers of project $project does not hold the compiled drivers and the runtime jar; run the verification first (docker compose -p $project -f compose.dev.yaml run --build --rm verify)" >&2
    exit 1
elif [ "$rc" -ne 0 ]; then
    cat "$W/preflight.log" >&2
    echo "FAIL: the volume jvm_drivers of project $project could not be read (docker status $rc)" >&2
    exit 1
fi

for jdk in $JDKS; do
    for lane in $LANES; do
        (for name in $(printf '%s' "$lane" | tr , ' '); do run_case "$jdk" "$name" || true; done) &
        JOBS="$JOBS $!"
    done
done
# shellcheck disable=SC2086
for job in $JOBS; do wait "$job" || true; done
JOBS=""

fails=0
for jdk in $JDKS; do
    echo "== JDK $jdk"
    for name in $CASES; do
        [ -f "$W/out/$jdk-$name" ] || : > "$W/out/$jdk-$name"
        cat "$W/out/$jdk-$name"
        # A case that ends without a verdict (a crashed subshell) has none of its lines: it fails.
        grep -q '^PASS' "$W/out/$jdk-$name" || { echo "FAIL $jdk $name: the case printed no result"; fails=$((fails + 1)); }
        fails=$((fails + $(grep -c '^FAIL' "$W/out/$jdk-$name" || true)))
    done
done

# Control: a wrong expected status is a failure to the same check.
JDK=-
wrong=$(check "control: a wrong expectation (a status of 0 expected as 143)" 0 143)
case "$wrong" in
    FAIL*) echo "PASS control: check reports a wrong expected status as: $wrong" ;;
    *) echo "FAIL control: check did not report a wrong expected status"; fails=$((fails + 1)) ;;
esac

if [ "$fails" -ne 0 ]; then
    echo "FAIL: $fails check(s) of the JVM as process 1 of a container failed" >&2
    exit 1
fi
echo "OK: the JVM as process 1 of a container with no capability, on JDK 27 and JDK 17: the cases listed in the header ended with the statuses and the observations it names"
