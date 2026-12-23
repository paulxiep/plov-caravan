#!/bin/sh
# Starts @MAIN@ from the folder this file is in, wherever that is. The JVM takes this process's place, so a signal sent
# here reaches it. Nothing is written into the folder.
set -eu
HERE=$(cd "$(dirname "$0")/.." && pwd)
exec java -classpath "@CLASSPATH@" @MAIN@ "$@"
