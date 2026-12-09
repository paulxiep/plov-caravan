#!/bin/sh
# An installed wheel of the SDK and of a described wagon, with no source tree on
# the path and from another working directory: the wagon serves; a code change
# against the shipped description refuses; a missing description refuses.
#
# Usage: wheel_test.sh <repository root> <description to generate a caller from>
# Needs hatchling and mypy in the running Python's environment, and network
# access to the package index: it installs into a fresh environment, which must
# fetch the SDK's one dependency (pydantic).
set -eu

ROOT=$1
DESCRIPTION=$2
T=$(mktemp -d)
trap 'kill "$SERVER" 2>/dev/null || true; rm -rf "$T"' EXIT
SERVER=
# A free port, asked of the kernel.
PORT=$(python -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
TOKEN=wheel-test-secret

# 1. Build both wheels, the SDK and the author's package.
mkdir "$T/wheels"
pip wheel --quiet --no-deps --no-build-isolation -w "$T/wheels" "$ROOT/rpc/python"
pip wheel --quiet --no-deps --no-build-isolation -w "$T/wheels" "$ROOT/conformance/drivers/python/described"
python - "$T/wheels" <<'PY'
import glob
import sys
import zipfile

names = {}
for path in glob.glob(sys.argv[1] + "/*.whl"):
    names[path] = zipfile.ZipFile(path).namelist()
sdk = next(n for p, n in names.items() if "caravan_rpc-" in p)
author = next(n for p, n in names.items() if "conformance_described-" in p)
assert "caravan_rpc/py.typed" in sdk, "the SDK wheel lacks py.typed"
assert "conformance_described/conformance-1.2.0.interface.json" in author, "the description is not in the wheel"
print("wheels hold py.typed and the description as package data")
PY

# 2. A fresh environment with the two wheels, and a working directory with nothing in it.
python -m venv "$T/venv"
"$T/venv/bin/pip" install --quiet --no-cache-dir "$T"/wheels/*.whl
mkdir "$T/elsewhere" "$T/scripts"
PY="$T/venv/bin/python"
PKG=$("$PY" -I -c 'import conformance_described, pathlib; print(pathlib.Path(conformance_described.__file__).parent)')
case "$PKG" in "$T"/venv/*) ;; *) echo "FAIL: conformance_described is not the installed copy: $PKG" >&2; exit 1 ;; esac
"$PY" -I -c 'import caravan_rpc, sys
assert "/site-packages/" in caravan_rpc.__file__, caravan_rpc.__file__
assert not any(p.startswith(sys.argv[1]) for p in sys.path), sys.path' "$ROOT"
test -f "$PKG/conformance-1.2.0.interface.json"
cp "$PKG/conformance-1.2.0.interface.json" "$T/shipped.json"

cat > "$T/scripts/serve.py" <<'PY'
from caravan_rpc import provide, serve
from conformance_described import Conformance, ConformanceImpl

provide(Conformance, ConformanceImpl())
serve(Conformance)
PY
cat > "$T/scripts/call.py" <<'PY'
import sys

from caravan_rpc import client
from conformance_described import CardDeclined, Conformance

stub = client(Conformance, url=sys.argv[1], token=sys.argv[2])
print(stub.echo_scalars(s="x", n=1, f=1.5, flag=True, maybe=None))
try:
    stub.fail_logical("CardDeclined", "declined", with_details=True)
except CardDeclined as exc:
    print("declined:", exc.message, exc.details)
PY

serve_expect_refusal() { # <code>
  set +e
  (cd "$T/elsewhere" && PORT=$PORT CARAVAN_RPC_SHARED_SECRET=$TOKEN timeout 20 "$PY" -I "$T/scripts/serve.py" 2> "$T/stderr")
  status=$?
  set -e
  test "$status" -eq 2 || { echo "FAIL: expected exit 2, got $status" >&2; cat "$T/stderr" >&2; exit 1; }
  test "$(cat "$T/stderr")" = "caravan-rpc: refused: $1: Conformance" || { echo "FAIL: stderr was:" >&2; cat "$T/stderr" >&2; exit 1; }
  echo "refused $1, exit 2"
}

# 3. It serves, and a caller built in the same installed environment calls it.
cd "$T/elsewhere"
PORT=$PORT CARAVAN_RPC_SHARED_SECRET=$TOKEN "$PY" -I "$T/scripts/serve.py" > "$T/serve.log" 2>&1 &
SERVER=$!
n=0
until "$PY" -I -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:$PORT/_caravan/health')" 2> /dev/null; do
  n=$((n + 1))
  test "$n" -lt 100 || { echo "FAIL: the installed wagon did not become healthy" >&2; cat "$T/serve.log" >&2; exit 1; }
  kill -0 "$SERVER" || { echo "FAIL: the installed wagon exited" >&2; cat "$T/serve.log" >&2; exit 1; }
  sleep 0.2
done
"$PY" -I "$T/scripts/call.py" "http://127.0.0.1:$PORT" "$TOKEN" | tee "$T/call.out"
grep -q "^declined: declined " "$T/call.out"
kill "$SERVER"
wait "$SERVER" 2> /dev/null || true
SERVER=

# 4. A generated caller type-checks against the installed, typed SDK.
"$PY" -I -m caravan_rpc.describe generate "$DESCRIPTION" --out "$T/caller"
mypy --strict --python-executable "$PY" "$T/caller/conformance_caller.py"

# 5. The shipped description no longer agrees with the code: refused before the port opens.
sed -i 's/"default": 7,/"default": 8,/' "$PKG/conformance-1.2.0.interface.json"
cmp -s "$T/shipped.json" "$PKG/conformance-1.2.0.interface.json" && { echo "FAIL: the edit changed nothing" >&2; exit 1; }
serve_expect_refusal description-mismatch

# 6. The shipped description is missing: refused.
rm "$PKG/conformance-1.2.0.interface.json"
serve_expect_refusal description-invalid
echo "OK: the installed wagon serves, and refuses a mismatched or a missing description"
