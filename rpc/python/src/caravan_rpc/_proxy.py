"""Wire 2 ``client(I)`` dispatch proxy.

``client(I)`` runs the start-up contract's caller checks and takes the callee
for ``I`` from the settings snapshot (``wire/startup-v2.md``): the address from
``CARAVAN_RPC_PEER_<I>``, then the ``CARAVAN_RPC_PEERS`` entry, else local.
When the callee is local (no configuration, ``inproc``, or an interface this
process serves), ``client(I).method`` returns the registered impl's bound
method directly with zero wrapping.

Peer table shape:

    {
      "LLMExtraction": {"mode": "inproc"},
      "Embedder":      {"mode": "http",     "url": "http://embedder:8080"},
      "Fraud":         {"mode": "function", "url": "https://..."}
    }
"""

from __future__ import annotations

import asyncio
import contextvars
import errno
import functools
import http.client
import inspect
import io
import math
import socket
import threading
import time
import urllib.error
import urllib.request
from collections.abc import Callable
from typing import Any
from urllib.parse import urlparse

from . import _codec, _interface, _jsontext, _pinned, _registry, _stack, _startup
from ._errors import (
    BadArgumentError,
    RpcAuthError,
    RpcContractError,
    RpcTransportError,
)
from ._trace import current_trace_context
from ._wire import (
    CODE_BAD_ARGUMENT,
    HEADER_AUTHORIZATION,
    HEADER_INTERFACE,
    HEADER_TRACEPARENT,
    HEADER_TRACESTATE,
    HEADER_WIRE_VERSION,
    PATH_PREFIX,
    WIRE_VERSION,
    is_json_content_type,
)

_DEFAULT_TIMEOUT_SECONDS = 30.0
_REAL_CREATE_CONNECTION = socket.create_connection
_MAX_CONCURRENT_LOOKUPS = 32
_LOOKUP_SEMAPHORE = threading.BoundedSemaphore(_MAX_CONCURRENT_LOOKUPS)


class _CallAbortedError(OSError):
    """Internal signal raised when an in-flight async call is cancelled."""


class _CancelToken:
    """Thread-safe cancellation token with immediate wakeup callbacks."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._cancelled = False
        self._callbacks: list[Callable[[], None]] = []

    def is_set(self) -> bool:
        with self._lock:
            return self._cancelled

    def set(self) -> None:
        with self._lock:
            if self._cancelled:
                return
            self._cancelled = True
            cbs = list(self._callbacks)
            self._callbacks.clear()
        for cb in cbs:
            try:
                cb()
            except Exception:
                pass

    def add_callback(self, cb: Callable[[], None]) -> None:
        run_now = False
        with self._lock:
            if self._cancelled:
                run_now = True
            else:
                self._callbacks.append(cb)
        if run_now:
            try:
                cb()
            except Exception:
                pass


def _call_with_deadline(
    fn: Callable[..., Any],
    deadline: float,
    /,
    *args: Any,
    aborted: _CancelToken | None = None,
    on_late_result: Callable[[Any], None] | None = None,
    **kwargs: Any,
) -> Any:
    """Run ``fn(*args, **kwargs)`` bounded by ``deadline``, ``aborted``, and lookup cap."""
    if aborted is not None and aborted.is_set():
        raise _CallAbortedError("request cancelled")
    remaining = deadline - time.monotonic()
    if remaining <= 0:
        raise TimeoutError("deadline exceeded")
    sem = _LOOKUP_SEMAPHORE
    if aborted is None:
        if not sem.acquire(timeout=remaining):
            raise TimeoutError("deadline exceeded")
    else:
        while True:
            if aborted.is_set():
                raise _CallAbortedError("request cancelled")
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise TimeoutError("deadline exceeded")
            if sem.acquire(timeout=min(remaining, 0.02)):
                break
    if aborted is not None and aborted.is_set():
        sem.release()
        raise _CallAbortedError("request cancelled")
    remaining = deadline - time.monotonic()
    if remaining <= 0:
        sem.release()
        raise TimeoutError("deadline exceeded")

    done = threading.Event()
    state: dict[str, Any] = {"timed_out": False}
    lock = threading.Lock()

    if aborted is not None:
        aborted.add_callback(done.set)

    def _worker() -> None:
        try:
            try:
                res = fn(*args, **kwargs)
            except BaseException as exc:
                with lock:
                    state["error"] = exc
                done.set()
                return
            with lock:
                late = state["timed_out"]
                if not late:
                    state["result"] = res
            done.set()
            if late and on_late_result is not None:
                try:
                    on_late_result(res)
                except Exception:
                    pass
        finally:
            sem.release()

    th = threading.Thread(target=_worker, daemon=True)
    try:
        th.start()
    except RuntimeError as exc:
        sem.release()
        raise OSError(f"no thread can be started: {exc}") from exc
    except BaseException:
        sem.release()
        raise
    done.wait(timeout=remaining)
    with lock:
        if aborted is not None and aborted.is_set():
            state["timed_out"] = True
            late_res = state.pop("result", None)
            cancelled = True
        elif not done.is_set() or ("result" not in state and "error" not in state):
            state["timed_out"] = True
            late_res = None
            cancelled = False
        else:
            late_res = None
            cancelled = False
    if cancelled:
        if late_res is not None and on_late_result is not None:
            try:
                on_late_result(late_res)
            except Exception:
                pass
        raise _CallAbortedError("request cancelled")
    if state["timed_out"]:
        raise TimeoutError("deadline exceeded")
    if "error" in state:
        raise state["error"]
    if time.monotonic() > deadline:
        if on_late_result is not None and "result" in state:
            try:
                on_late_result(state["result"])
            except Exception:
                pass
        raise TimeoutError("deadline exceeded")
    return state["result"]


def _create_connection_with_deadline(
    address: tuple[str, int],
    deadline: float,
    source_address: Any = None,
    *,
    aborted: _CancelToken | None = None,
) -> socket.socket:
    """Resolve and connect using one remaining monotonic deadline across all attempts."""
    host, port = address
    if aborted is not None and aborted.is_set():
        raise _CallAbortedError("request cancelled")
    if deadline - time.monotonic() <= 0:
        raise TimeoutError("deadline exceeded")
    addrs = _call_with_deadline(
        socket.getaddrinfo, deadline, host, port, 0, socket.SOCK_STREAM, aborted=aborted
    )
    if aborted is not None and aborted.is_set():
        raise _CallAbortedError("request cancelled")
    if not addrs:
        raise OSError("getaddrinfo returns an empty list")
    last_err: OSError | None = None
    for af, socktype, proto, _, sa in addrs:
        if aborted is not None and aborted.is_set():
            raise _CallAbortedError("request cancelled")
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError("deadline exceeded")
        sock: socket.socket | None = None
        try:
            sock = socket.socket(af, socktype, proto)
            sock.settimeout(remaining)
            if source_address:
                sock.bind(source_address)
            sock.connect(sa)
            if aborted is not None and aborted.is_set():
                sock.close()
                raise _CallAbortedError("request cancelled")
            if deadline - time.monotonic() <= 0:
                sock.close()
                raise TimeoutError("deadline exceeded")
            return sock
        except _CallAbortedError:
            if sock is not None:
                sock.close()
            raise
        except OSError as exc:
            if sock is not None:
                sock.close()
            last_err = exc
            if aborted is not None and aborted.is_set():
                raise _CallAbortedError("request cancelled") from exc
            if deadline - time.monotonic() <= 0:
                raise TimeoutError("deadline exceeded") from exc
    if last_err is not None:
        raise last_err
    raise OSError("getaddrinfo returns an empty list")


def _open_connection_sock(
    conn: Any,
    deadline: float,
    aborted: _CancelToken | None = None,
) -> socket.socket:
    """Open a TCP socket for ``conn`` honoring ``deadline`` and ``aborted``."""
    if aborted is not None and aborted.is_set():
        raise _CallAbortedError("request cancelled")
    if (
        conn._create_connection is _REAL_CREATE_CONNECTION
        and socket.create_connection is _REAL_CREATE_CONNECTION
    ):
        return _create_connection_with_deadline(
            (conn.host, conn.port), deadline, conn.source_address, aborted=aborted
        )
    create_fn = (
        socket.create_connection
        if socket.create_connection is not _REAL_CREATE_CONNECTION
        else conn._create_connection
    )
    remaining = deadline - time.monotonic()
    if remaining <= 0:
        raise TimeoutError("deadline exceeded")
    return _call_with_deadline(
        create_fn,
        deadline,
        (conn.host, conn.port),
        remaining,
        conn.source_address,
        aborted=aborted,
        on_late_result=lambda s: s.close(),
    )


class _NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    """Disable automatic redirect following so POST RPCs never replay or mutate."""

    def redirect_request(  # type: ignore[override]
        self, req: Any, fp: Any, code: int, msg: str, headers: Any, newurl: str
    ) -> None:
        return None


class _DeadlineSocket:
    """Socket wrapper enforcing one monotonic deadline and cancellation across every I/O op."""

    def __init__(
        self, sock: Any, deadline: float, aborted: _CancelToken | None = None
    ) -> None:
        self._sock = sock
        self._deadline = deadline
        self._aborted = aborted
        self._io_refs = 0
        self._closed = False
        self._real_closed = False

    def _apply_deadline(self) -> None:
        if self._aborted is not None and self._aborted.is_set():
            raise _CallAbortedError("request cancelled")
        remaining = self._deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError("deadline exceeded")
        if self._sock.fileno() != -1:
            self._sock.settimeout(remaining)

    def _real_close(self) -> None:
        if not self._real_closed:
            self._real_closed = True
            self._sock.close()

    def recv(self, bufsize: int, flags: int = 0) -> bytes:
        self._apply_deadline()
        if flags:
            return self._sock.recv(bufsize, flags)
        return self._sock.recv(bufsize)

    def recv_into(self, buffer: Any, nbytes: int = 0, flags: int = 0) -> int:
        self._apply_deadline()
        if flags:
            return self._sock.recv_into(buffer, nbytes, flags)
        if nbytes:
            return self._sock.recv_into(buffer, nbytes)
        return self._sock.recv_into(buffer)

    def send(self, data: Any, flags: int = 0) -> int:
        self._apply_deadline()
        if flags:
            return self._sock.send(data, flags)
        return self._sock.send(data)

    def sendall(self, data: Any, flags: int = 0) -> None:
        view = memoryview(data).cast("B")
        total = len(view)
        sent = 0
        while sent < total:
            self._apply_deadline()
            n = self._sock.send(view[sent:], flags) if flags else self._sock.send(view[sent:])
            if n == 0:
                raise OSError("socket connection broken")
            sent += n

    def makefile(self, mode: str = "r", buffering: int | None = None, **kwargs: Any) -> Any:
        if mode != "rb":
            return self._sock.makefile(mode, buffering, **kwargs)
        raw = socket.SocketIO(self, "rb")  # type: ignore[arg-type]
        self._io_refs += 1
        if buffering is None or buffering < 0:
            buffering = io.DEFAULT_BUFFER_SIZE
        if buffering == 0:
            return raw
        return io.BufferedReader(raw, buffering)

    def _decref_socketios(self) -> None:
        if self._io_refs > 0:
            self._io_refs -= 1
        if self._closed and self._io_refs <= 0:
            self._real_close()

    def close(self) -> None:
        self._closed = True
        if self._io_refs <= 0:
            self._real_close()

    def fileno(self) -> int:
        return self._sock.fileno()

    def __getattr__(self, name: str) -> Any:
        return getattr(self._sock, name)


class _DeadlineHTTPConnection(http.client.HTTPConnection):
    """HTTPConnection enforcing a single monotonic deadline and cancellation across all phases."""

    def __init__(
        self,
        *args: Any,
        deadline: float,
        aborted: _CancelToken | None = None,
        **kwargs: Any,
    ) -> None:
        self._deadline = deadline
        self._aborted = aborted
        super().__init__(*args, **kwargs)

    def _remaining(self) -> float:
        if self._aborted is not None and self._aborted.is_set():
            raise _CallAbortedError("request cancelled")
        remaining = self._deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError("deadline exceeded")
        return remaining

    def connect(self) -> None:
        raw_sock = _open_connection_sock(self, self._deadline, aborted=self._aborted)
        try:
            try:
                raw_sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            except OSError as exc:
                if exc.errno != errno.ENOPROTOOPT:
                    raise
            self._remaining()
            self.sock = _DeadlineSocket(
                raw_sock, self._deadline, aborted=self._aborted
            )  # type: ignore[assignment]
            if self._tunnel_host:
                self._tunnel()
        except BaseException:
            if self.sock is not None:
                self.close()
            else:
                raw_sock.close()
            raise


class _DeadlineHTTPSConnection(http.client.HTTPSConnection):
    """HTTPSConnection enforcing a single monotonic deadline and cancellation across all phases."""

    def __init__(
        self,
        *args: Any,
        deadline: float,
        aborted: _CancelToken | None = None,
        **kwargs: Any,
    ) -> None:
        self._deadline = deadline
        self._aborted = aborted
        super().__init__(*args, **kwargs)

    def _remaining(self) -> float:
        if self._aborted is not None and self._aborted.is_set():
            raise _CallAbortedError("request cancelled")
        remaining = self._deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError("deadline exceeded")
        return remaining

    def connect(self) -> None:
        raw_sock = _open_connection_sock(self, self._deadline, aborted=self._aborted)
        try:
            try:
                raw_sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            except OSError as exc:
                if exc.errno != errno.ENOPROTOOPT:
                    raise
            self._remaining()
            self.sock = _DeadlineSocket(
                raw_sock, self._deadline, aborted=self._aborted
            )  # type: ignore[assignment]
            if self._tunnel_host:
                self._tunnel()
            server_hostname = self._tunnel_host if self._tunnel_host else self.host
            raw_sock.settimeout(self._remaining())
            ssl_sock = self._context.wrap_socket(raw_sock, server_hostname=server_hostname)
            self._remaining()
            self.sock = _DeadlineSocket(
                ssl_sock, self._deadline, aborted=self._aborted
            )  # type: ignore[assignment]
        except BaseException:
            if self.sock is not None:
                self.close()
            else:
                raw_sock.close()
            raise


class _DeadlineHTTPHandler(urllib.request.HTTPHandler):
    def http_open(self, req: urllib.request.Request) -> Any:
        deadline = getattr(req, "_caravan_deadline", None)
        if deadline is None:
            timeout = req.timeout if req.timeout is not None else _DEFAULT_TIMEOUT_SECONDS
            deadline = time.monotonic() + timeout
        aborted = getattr(req, "_caravan_aborted", None)
        return self.do_open(
            lambda host, **kw: _DeadlineHTTPConnection(
                host, deadline=deadline, aborted=aborted, **kw
            ),
            req,
        )


class _DeadlineHTTPSHandler(urllib.request.HTTPSHandler):
    def https_open(self, req: urllib.request.Request) -> Any:
        deadline = getattr(req, "_caravan_deadline", None)
        if deadline is None:
            timeout = req.timeout if req.timeout is not None else _DEFAULT_TIMEOUT_SECONDS
            deadline = time.monotonic() + timeout
        aborted = getattr(req, "_caravan_aborted", None)
        return self.do_open(
            lambda host, **kw: _DeadlineHTTPSConnection(
                host, deadline=deadline, aborted=aborted, **kw
            ),
            req,
            context=self._context,
        )


_NO_REDIRECT_OPENER = urllib.request.build_opener(
    _NoRedirectHandler,
    _DeadlineHTTPHandler,
    _DeadlineHTTPSHandler,
)


def _open_request(req: urllib.request.Request, timeout: float) -> Any:
    """Execute one HTTP request with redirects disabled and zero automatic retries."""
    return _NO_REDIRECT_OPENER.open(req, timeout=timeout)


def _has_valid_wire_headers(headers: Any) -> bool:
    version = _get_single_header_ci(headers, HEADER_WIRE_VERSION)
    ct = _get_single_header_ci(headers, "Content-Type")
    return version is not None and version.strip(" \t") == WIRE_VERSION and ct is not None and is_json_content_type(ct)


def _parse_error_fields(headers: Any, raw_body: bytes) -> tuple[str, str, bool]:
    """Extract ``(code, message, is_valid_envelope)`` from a non-200 HTTP error body.

    A code and verbatim wire message are extracted only when both Wire 2
    response headers are valid and the body is a complete, strict Wire 2 error
    envelope. Otherwise ``is_valid_envelope`` is ``False``, ``code`` is ``""``,
    and the beginning of valid UTF-8 text (at most 512 characters) is returned.
    """
    if not _has_valid_wire_headers(headers):
        return "", _body_text(raw_body), False
    try:
        answer = _jsontext.read(
            raw_body,
            parse_int=_finite_response_int,
            parse_float=_finite_response_float,
            parse_constant=_finite_response_float,
        )
    except Exception:
        return "", _body_text(raw_body), False
    if not answer.sound:
        return "", "", False
    parsed = answer.value
    if (
        type(parsed) is dict
        and set(parsed.keys()) == {"ok", "error"}
        and parsed["ok"] is False
    ):
        err = parsed["error"]
        if (
            type(err) is dict
            and set(err.keys()).issubset({"code", "message", "details"})
            and "code" in err
            and type(err["code"]) is str
            and err["code"] != ""
            and "message" in err
            and type(err["message"]) is str
        ):
            return err["code"], err["message"], True
    return "", _body_text(raw_body), False


def _body_text(raw_body: bytes) -> str:
    try:
        return raw_body.decode("utf-8").strip()[:512]
    except UnicodeDecodeError:
        return ""


def _get_single_header_ci(headers: Any, name: str) -> str | None:
    if headers is None:
        return None
    if hasattr(headers, "get_all"):
        vals = headers.get_all(name)
        if not vals or len(vals) != 1:
            return None
        return str(vals[0])
    target = name.lower()
    if hasattr(headers, "items"):
        matches = [str(v) for k, v in headers.items() if str(k).lower() == target]
        if len(matches) != 1:
            return None
        return matches[0]
    if hasattr(headers, "get"):
        val = headers.get(name)
        return None if val is None else str(val)
    return None


def _get_header_ci(headers: Any, name: str) -> str:
    val = _get_single_header_ci(headers, name)
    return "" if val is None else val


def _raise_non_200(
    status: int,
    code: str,
    msg: str,
    full_url: str,
    *,
    is_envelope: bool = False,
    cause: BaseException | None = None,
) -> Any:
    if not is_envelope:
        msg = msg[:512]
    if status == 401:
        raise RpcAuthError(status=401, code=code, message=msg) from None
    if status in (400, 404, 413):
        raise RpcContractError(status=status, code=code, message=msg) from None
    display = f"HTTP {status} from {full_url}: {msg}" if msg else f"HTTP {status} from {full_url}"
    raise RpcTransportError(msg, status=status, code=code, display=display) from cause


def _finite_response_float(token: str) -> float:
    value = float(token)
    if not math.isfinite(value):
        raise ValueError("response number exceeds the finite Wire 2 range")
    return value


def _finite_response_int(token: str) -> int:
    _finite_response_float(token)
    return int(token)


def _parse_ok_response(
    interface_cls: type,
    method_name: str,
    headers: Any,
    raw_body: bytes,
) -> Any:
    """Strictly validate HTTP 200 Wire 2 headers and JSON envelope."""
    version = _get_header_ci(headers, HEADER_WIRE_VERSION)
    if version.strip(" \t") != WIRE_VERSION:
        raise RpcTransportError(
            f"HTTP 200 missing or invalid {HEADER_WIRE_VERSION} header (got {version!r})",
            status=200,
        )
    ct = _get_header_ci(headers, "Content-Type")
    if not is_json_content_type(ct):
        raise RpcTransportError(
            f"HTTP 200 missing or invalid Content-Type header (got {ct!r})",
            status=200,
        )
    try:
        answer = _jsontext.read(
            raw_body,
            parse_int=_finite_response_int,
            parse_float=_finite_response_float,
            parse_constant=_finite_response_float,
        )
    except Exception as exc:
        raise RpcTransportError(f"HTTP 200 malformed JSON response: {exc}", status=200) from exc
    if not answer.sound:
        raise RpcTransportError(
            f"HTTP 200 malformed JSON response: {answer.fault()}", status=200
        )
    parsed = answer.value

    if type(parsed) is not dict:
        raise RpcTransportError("HTTP 200 response must be a JSON object", status=200)
    if "ok" not in parsed or type(parsed["ok"]) is not bool:
        raise RpcTransportError("HTTP 200 response 'ok' must be a boolean", status=200)

    if parsed["ok"] is True:
        if set(parsed.keys()) != {"ok", "result"}:
            raise RpcTransportError(
                "HTTP 200 ok:true response must contain only 'ok' and 'result'",
                status=200,
            )
        try:
            return _codec.decode_return(
                interface_cls, method_name, parsed["result"], nesting=answer.nesting
            )
        except (BadArgumentError, RecursionError, _stack.NoThreadError) as exc:
            raise RpcTransportError(
                f"HTTP 200 invalid result payload: {exc}", status=200
            ) from exc

    if set(parsed.keys()) != {"ok", "error"}:
        raise RpcTransportError(
            "HTTP 200 ok:false response must contain only 'ok' and 'error'",
            status=200,
        )
    err = parsed["error"]
    if type(err) is not dict:
        raise RpcTransportError("HTTP 200 'error' must be a JSON object", status=200)
    if not set(err.keys()).issubset({"code", "message", "details"}):
        raise RpcTransportError("HTTP 200 'error' contains unknown keys", status=200)
    if "code" not in err or type(err["code"]) is not str or not err["code"]:
        raise RpcTransportError("HTTP 200 'error.code' must be a non-empty string", status=200)
    if "message" not in err or type(err["message"]) is not str:
        raise RpcTransportError("HTTP 200 'error.message' must be a string", status=200)

    has_details = "details" in err
    details = err["details"] if has_details else None
    # The typed error when the method declares this code and the details
    # agree with its declaration; otherwise the generic remote error.
    try:
        error = _interface.remote_error(
            interface_cls,
            method_name,
            err["code"],
            err["message"],
            details,
            has_details,
            nesting=answer.nesting,
        )
    except _stack.NoThreadError as exc:
        raise RpcTransportError(f"HTTP 200 error details not read: {exc}", status=200) from exc
    raise error


def _read_body_with_deadline(resp: Any, deadline: float, full_url: str) -> bytes:
    """Read the complete HTTP response body while enforcing ``deadline`` and length checks."""
    if time.monotonic() > deadline:
        raise TimeoutError(f"deadline exceeded reading response from {full_url}")
    data = resp.read()
    if time.monotonic() > deadline:
        raise TimeoutError(f"deadline exceeded reading response from {full_url}")
    if not getattr(resp, "chunked", False):
        headers = getattr(resp, "headers", None)
        cl_hdr = _get_header_ci(headers, "Content-Length").strip()
        if cl_hdr:
            try:
                expected_len = int(cl_hdr)
            except ValueError:
                expected_len = -1
            if expected_len >= 0 and len(data) < expected_len:
                raise http.client.IncompleteRead(data, expected_len - len(data))
    return data


def _execute_request(
    interface_cls: type,
    method_name: str,
    req: urllib.request.Request,
    full_url: str,
    timeout: float,
    *,
    deadline: float | None = None,
    aborted: _CancelToken | None = None,
) -> Any:
    """Send a single prepared Wire 2 POST request and map its response/error."""
    if aborted is not None and aborted.is_set():
        return None
    eff_deadline = deadline if deadline is not None else (time.monotonic() + timeout)
    req._caravan_deadline = eff_deadline  # type: ignore[attr-defined]
    req._caravan_aborted = aborted  # type: ignore[attr-defined]
    try:
        remaining = eff_deadline - time.monotonic()
        if timeout <= 0 or remaining <= 0:
            raise TimeoutError(f"deadline exceeded calling {full_url}")
        if aborted is not None and aborted.is_set():
            return None
        open_timeout = timeout if deadline is None else min(timeout, remaining)
        with _open_request(req, timeout=open_timeout) as resp:
            if aborted is not None and aborted.is_set():
                return None
            if time.monotonic() > eff_deadline:
                raise TimeoutError(f"deadline exceeded calling {full_url}")
            status = getattr(resp, "status", 200)
            headers = getattr(resp, "headers", None)
            if status != 200:
                try:
                    raw_body = _read_body_with_deadline(resp, eff_deadline, full_url)
                except _CallAbortedError:
                    if aborted is not None and aborted.is_set():
                        return None
                    raise RpcTransportError(
                        f"transport failure to {full_url}: request cancelled", status=0
                    ) from None
                except TimeoutError as texc:
                    if aborted is not None and aborted.is_set():
                        return None
                    raise RpcTransportError(
                        f"transport failure to {full_url}: {texc}", status=0
                    ) from texc
                except (OSError, http.client.HTTPException) as texc:
                    if aborted is not None and aborted.is_set():
                        return None
                    if time.monotonic() > eff_deadline:
                        raise RpcTransportError(
                            f"transport failure to {full_url}: {texc}", status=0
                        ) from texc
                    _raise_non_200(status, "", str(texc), full_url, cause=texc)
            else:
                raw_body = _read_body_with_deadline(resp, eff_deadline, full_url)
    except _CallAbortedError:
        if aborted is not None and aborted.is_set():
            return None
        raise RpcTransportError(
            f"transport failure to {full_url}: request cancelled", status=0
        ) from None
    except urllib.error.HTTPError as exc:
        if aborted is not None and aborted.is_set():
            return None
        status = exc.code
        if getattr(exc, "fp", None) is None:
            err_raw = b""
        else:
            try:
                err_raw = _read_body_with_deadline(exc, eff_deadline, full_url)
            except _CallAbortedError:
                if aborted is not None and aborted.is_set():
                    return None
                raise RpcTransportError(
                    f"transport failure to {full_url}: request cancelled", status=0
                ) from None
            except TimeoutError as texc:
                if aborted is not None and aborted.is_set():
                    return None
                raise RpcTransportError(
                    f"transport failure to {full_url}: {texc}", status=0
                ) from texc
            except (OSError, http.client.HTTPException) as texc:
                if aborted is not None and aborted.is_set():
                    return None
                if time.monotonic() > eff_deadline:
                    raise RpcTransportError(
                        f"transport failure to {full_url}: {texc}", status=0
                    ) from texc
                _raise_non_200(status, "", str(texc), full_url, cause=texc)
        code, msg, is_envelope = _parse_error_fields(getattr(exc, "headers", None), err_raw)
        if not is_envelope and not msg and not err_raw:
            msg = str(exc.reason)[:512]
        _raise_non_200(status, code, msg, full_url, is_envelope=is_envelope, cause=exc)
    except (TimeoutError, urllib.error.URLError, OSError, http.client.HTTPException) as exc:
        if aborted is not None and aborted.is_set():
            return None
        reason = getattr(exc, "reason", exc)
        raise RpcTransportError(f"transport failure to {full_url}: {reason}", status=0) from exc

    if status != 200:
        code, msg, is_envelope = _parse_error_fields(headers, raw_body)
        _raise_non_200(status, code, msg, full_url, is_envelope=is_envelope)
    return _parse_ok_response(interface_cls, method_name, headers, raw_body)


def _encode_request(
    interface_cls: type, method_name: str, args: tuple[Any, ...], kwargs: dict[str, Any]
) -> bytes:
    """The request body, or the contract error of arguments that no request can carry."""
    try:
        return _jsontext.write(_codec.encode_call(interface_cls, method_name, *args, **kwargs))
    except BadArgumentError as exc:
        raise RpcContractError(status=0, code=CODE_BAD_ARGUMENT, message=str(exc)) from exc


def _build_base_headers(interface_cls: type) -> dict[str, str]:
    """The Wire 2 headers of a request to ``interface_cls``.

    ``X-Caravan-Rpc-Interface`` is the identity of the interface being called,
    from that interface's own registration: ``<name>@<version>`` when it has a
    description, the bare name when it has none. A provider's onward call
    therefore carries its callee's identity, not its own interface's.
    """
    headers: dict[str, str] = {
        "Content-Type": "application/json",
        HEADER_WIRE_VERSION: WIRE_VERSION,
        HEADER_INTERFACE: _registry.identity_of(interface_cls),
    }
    tc = current_trace_context()
    if tc.traceparent:
        headers[HEADER_TRACEPARENT] = tc.traceparent
    if tc.tracestate:
        headers[HEADER_TRACESTATE] = tc.tracestate
    return headers


def _wrap_if_async(
    interface_cls: type,
    method_name: str,
    sync_with_deadline: Callable[..., Any],
    *,
    timeout: float,
    full_url: str,
) -> Callable[..., Any]:
    """Return an ``async def`` or sync dispatcher with deadline started before thread queuing."""
    orig = getattr(interface_cls, method_name)
    display_name = f"{interface_cls.__name__}.{method_name}"
    if inspect.iscoroutinefunction(orig):
        async def async_dispatch(*args: Any, **kwargs: Any) -> Any:
            if timeout <= 0:
                raise RpcTransportError(
                    f"transport failure to {full_url}: deadline exceeded", status=0
                )
            deadline = time.monotonic() + timeout
            aborted = _CancelToken()
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                aborted.set()
                raise RpcTransportError(
                    f"transport failure to {full_url}: deadline exceeded", status=0
                )
            call = functools.partial(
                contextvars.copy_context().run, sync_with_deadline, deadline, aborted, *args, **kwargs
            )
            try:
                work = asyncio.get_running_loop().run_in_executor(None, call)
            except RuntimeError as exc:
                # The executor keeps what it could start no thread for, and
                # would run it later.
                aborted.set()
                raise RpcTransportError(
                    f"transport failure to {full_url}: {exc}", status=0
                ) from exc
            try:
                return await asyncio.wait_for(work, timeout=remaining)
            except TimeoutError as exc:
                aborted.set()
                raise RpcTransportError(
                    f"transport failure to {full_url}: deadline exceeded", status=0
                ) from exc
            except asyncio.CancelledError:
                aborted.set()
                raise

        async_dispatch.__name__ = display_name
        async_dispatch.__qualname__ = display_name
        return async_dispatch

    def sync_dispatch(*args: Any, **kwargs: Any) -> Any:
        return sync_with_deadline(None, None, *args, **kwargs)

    sync_dispatch.__name__ = display_name
    sync_dispatch.__qualname__ = display_name
    return sync_dispatch


def _make_http_dispatcher(
    interface_cls: type,
    method_name: str,
    base_url: str,
    *,
    token: str | None = None,
    timeout: float = _DEFAULT_TIMEOUT_SECONDS,
) -> Callable[..., Any]:
    """Build the per-call HTTP Wire 2 dispatch closure for ``(interface, method)``."""
    full_url = f"{base_url.rstrip('/')}{PATH_PREFIX}{interface_cls.__name__}/{_pinned.wire_name(interface_cls, method_name)}"

    def dispatch_with_deadline(
        deadline: float | None,
        aborted: _CancelToken | None,
        /,
        *args: Any,
        **kwargs: Any,
    ) -> Any:
        if aborted is not None and aborted.is_set():
            return None
        if deadline is not None and deadline - time.monotonic() <= 0:
            raise RpcTransportError(
                f"transport failure to {full_url}: deadline exceeded", status=0
            )
        body = _encode_request(interface_cls, method_name, args, kwargs)

        if aborted is not None and aborted.is_set():
            return None
        if deadline is not None and deadline - time.monotonic() <= 0:
            raise RpcTransportError(
                f"transport failure to {full_url}: deadline exceeded", status=0
            )

        headers = _build_base_headers(interface_cls)
        if token:
            headers[HEADER_AUTHORIZATION] = f"Bearer {token}"

        req = urllib.request.Request(full_url, data=body, headers=headers, method="POST")
        return _execute_request(
            interface_cls,
            method_name,
            req,
            full_url,
            timeout,
            deadline=deadline,
            aborted=aborted,
        )

    return _wrap_if_async(
        interface_cls, method_name, dispatch_with_deadline, timeout=timeout, full_url=full_url
    )


def _region_from_function_url(function_url: str) -> str:
    """Extract the AWS region from ``https://<id>.lambda-url.<region>.on.aws/``."""
    host = urlparse(function_url).hostname or ""
    parts = host.split(".")
    if len(parts) >= 5 and parts[1] == "lambda-url" and parts[3] == "on" and parts[4] == "aws":
        return parts[2]
    raise ValueError(f"can't extract region from non-Function-URL: {function_url!r}")


def _make_lambda_dispatcher(
    interface_cls: type,
    method_name: str,
    function_url: str,
    *,
    timeout: float = _DEFAULT_TIMEOUT_SECONDS,
) -> Callable[..., Any]:
    """Build the per-call SigV4-signed Wire 2 dispatch closure for a Lambda Function URL."""
    try:
        from botocore.auth import SigV4Auth
        from botocore.awsrequest import AWSRequest
        from botocore.session import Session
    except ImportError as exc:
        raise RuntimeError(
            "lambda dispatch requires the [lambda] extra: pip install caravan-rpc[lambda]"
        ) from exc

    full_url = f"{function_url.rstrip('/')}{PATH_PREFIX}{interface_cls.__name__}/{_pinned.wire_name(interface_cls, method_name)}"
    region = _region_from_function_url(function_url)
    session = Session()

    def dispatch_with_deadline(
        deadline: float | None,
        aborted: _CancelToken | None,
        /,
        *args: Any,
        **kwargs: Any,
    ) -> Any:
        if aborted is not None and aborted.is_set():
            return None
        eff_deadline = deadline if deadline is not None else (time.monotonic() + timeout)
        if timeout <= 0 or eff_deadline - time.monotonic() <= 0:
            raise RpcTransportError(
                f"transport failure to {full_url}: deadline exceeded",
                status=0,
            )
        body = _encode_request(interface_cls, method_name, args, kwargs)

        if aborted is not None and aborted.is_set():
            return None
        if eff_deadline - time.monotonic() <= 0:
            raise RpcTransportError(
                f"transport failure to {full_url}: deadline exceeded",
                status=0,
            )

        def _resolve_frozen_creds() -> Any:
            creds = session.get_credentials()
            if creds is None:
                return None
            return creds.get_frozen_credentials()

        try:
            frozen = _call_with_deadline(_resolve_frozen_creds, eff_deadline, aborted=aborted)
        except _CallAbortedError:
            if aborted is not None and aborted.is_set():
                return None
            raise RpcTransportError(
                f"transport failure to {full_url}: request cancelled",
                status=0,
            ) from None
        except Exception as exc:
            if aborted is not None and aborted.is_set():
                return None
            raise RpcTransportError(
                f"transport failure to {full_url}: {exc}",
                status=0,
            ) from exc
        if frozen is None:
            raise RpcTransportError(
                f"no AWS credentials available for lambda dispatch to {full_url}",
                status=0,
            )
        if aborted is not None and aborted.is_set():
            return None
        if eff_deadline - time.monotonic() <= 0:
            raise RpcTransportError(
                f"transport failure to {full_url}: deadline exceeded",
                status=0,
            )

        headers = _build_base_headers(interface_cls)
        signed = AWSRequest(method="POST", url=full_url, data=body, headers=headers)
        try:
            SigV4Auth(frozen, "lambda", region).add_auth(signed)
        except Exception as exc:
            if aborted is not None and aborted.is_set():
                return None
            raise RpcTransportError(
                f"transport failure to {full_url}: {exc}",
                status=0,
            ) from exc

        if aborted is not None and aborted.is_set():
            return None
        if eff_deadline - time.monotonic() <= 0:
            raise RpcTransportError(
                f"transport failure to {full_url}: deadline exceeded",
                status=0,
            )

        req = urllib.request.Request(
            full_url,
            data=body,
            headers=dict(signed.headers.items()),
            method="POST",
        )
        return _execute_request(
            interface_cls,
            method_name,
            req,
            full_url,
            timeout,
            deadline=eff_deadline,
            aborted=aborted,
        )

    return _wrap_if_async(
        interface_cls, method_name, dispatch_with_deadline, timeout=timeout, full_url=full_url
    )


class _ClientProxy:
    """Dispatch proxy returned by ``client(I)``.

    ``client(I).method`` is a callable that picks its target when it is
    called: what the process serves can change (a listener starts or stops, an
    application mounts or shuts down), and a saved method follows the change.
    The proxy keeps its current decision, keyed by the registry and serving
    generations, and nothing process-wide grows with the number of clients.
    """

    __slots__ = ("_interface", "_url", "_token", "_timeout", "_decision", "__weakref__")

    def __init__(
        self,
        interface_cls: type,
        *,
        url: str | None = None,
        token: str | None = None,
        timeout: float | None = None,
    ) -> None:
        if not getattr(interface_cls, "__caravan_wagon__", False):
            raise TypeError(
                f"{interface_cls.__name__} is not @wagon-decorated; "
                "client() requires a @wagon interface."
            )
        self._interface = interface_cls
        self._url = url
        self._token = token
        self._timeout = timeout
        self._decision: tuple[Any, ...] | None = None
        # Caller checks against the wagons known now; refusals raise StartupRefusal.
        callee, _ = self._route()
        if callee.remote:
            _codec.bind_interface(interface_cls)
            # A remote callee's description: a contract error, never a refusal.
            _startup.check_caller_description(interface_cls)

    def _decide(self) -> tuple[Any, ...]:
        """The current decision ``(key, callee, token, targets)``, made again when
        the registry or serving generation changes. Callers use the one tuple
        returned, never ``self._decision`` again: another thread may replace it."""
        key = (_registry.generation(), _startup.serving_generation())
        decision = self._decision
        if decision is None or decision[0] != key:
            callee, token_value = _startup.resolve_client(
                self._interface, url=self._url, token=self._token, timeout=self._timeout
            )
            decision = (key, callee, token_value, {})
            self._decision = decision
        return decision

    def _route(self) -> tuple[Any, str | None]:
        """The current callee and token."""
        decision = self._decide()
        return decision[1], decision[2]

    def _target(self, method_name: str) -> Callable[..., Any]:
        """What a call to ``method_name`` goes to now.

        A target is built from one decision and cached in that same decision,
        so a refresh by another thread meanwhile can never adopt a stale one.
        """
        _, callee, token_value, targets = self._decide()
        target = targets.get(method_name)
        if target is not None:
            return target
        # Self-dispatch is the resolver's: an interface this process serves now
        # is local, unless code gave an explicit address.
        if not callee.remote:
            target = getattr(_registry.lookup(self._interface), method_name)
        else:
            # The callee may have become remote after the client was built.
            _startup.check_caller_description(self._interface)
            timeout = float(callee.timeout_ms) / 1000.0
            if callee.mode == "http":
                target = _make_http_dispatcher(
                    self._interface,
                    method_name,
                    callee.url or "",
                    token=token_value,
                    timeout=timeout,
                )
            else:
                target = _make_lambda_dispatcher(
                    self._interface,
                    method_name,
                    callee.url or "",
                    timeout=timeout,
                )
        targets[method_name] = target
        return target

    def __repr__(self) -> str:
        callee, _ = self._route()
        mode = callee.mode
        if mode == "local":
            mode = f"local({callee.reason})"
        return f"<caravan_rpc.client {self._interface.__name__} mode={mode}>"

    def __getattr__(self, method_name: str) -> Callable[..., Any]:
        if method_name.startswith("_"):
            raise AttributeError(method_name)
        methods = self._interface.__caravan_methods__
        if method_name not in methods:
            raise AttributeError(
                f"{self._interface.__name__} has no @wagon method {method_name!r}; "
                f"declared methods: {sorted(methods)}"
            )
        declared = getattr(self._interface, method_name)
        target_of = self._target

        if inspect.iscoroutinefunction(declared):

            async def call_async(*args: Any, **kwargs: Any) -> Any:
                return await target_of(method_name)(*args, **kwargs)

            call: Callable[..., Any] = call_async
        else:

            def call_sync(*args: Any, **kwargs: Any) -> Any:
                return target_of(method_name)(*args, **kwargs)

            call = call_sync
        call.__name__ = method_name
        call.__qualname__ = f"{self._interface.__name__}.{method_name}"
        call.__doc__ = declared.__doc__
        return call


def client(
    interface_cls: type,
    *,
    url: str | None = None,
    token: str | None = None,
    timeout: float | None = None,
) -> _ClientProxy:
    """Return a dispatch proxy for ``interface_cls``.

    ``url``, ``token`` and ``timeout`` (seconds) given in code win over the
    settings, for this proxy only.
    """
    return _ClientProxy(interface_cls, url=url, token=token, timeout=timeout)
