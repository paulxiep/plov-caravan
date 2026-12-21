#!/bin/sh
# The driver as the runner starts it (--client-cmd "sh run-driver.sh <version> <log> <answer>"; the runner
# appends --target-url and --vectors): it runs the typed caller of one version, keeps a copy of what it printed
# in <log>, and prints it. <answer> is `none` for the driver's own lines, and in a control one change to them,
# which stands for a driver that answers wrongly:
#   declared-generic  every declared error is reported as the generic one ("declared":false)
#   drop-last         the last call's line is not printed (a silent subset)
#
# Usage: DRIVER_CLASSES=<classes> RUNTIME_JAR=<jar> sh run-driver.sh <version> <log> <answer> [driver arguments]
set -eu

version="$1"
log="$2"
answer="$3"
shift 3
raw=$(mktemp)
if ! java -classpath "$DRIVER_CLASSES:$RUNTIME_JAR" conformance.driver.Main --caller-version "$version" "$@" > "$raw"; then
    echo "FAIL: the driver of $version failed" >&2
    exit 1
fi
case "$answer" in
    none) cat "$raw" ;;
    declared-generic) sed 's/"declared":true/"declared":false/' "$raw" ;;
    drop-last) sed '$d' "$raw" ;;
    *) echo "unknown answer $answer" >&2; exit 2 ;;
esac | tee "$log"
