"""``python -m caravan_rpc.describe``: export, check and format interface descriptions.

::

    python -m caravan_rpc.describe export <module>:<Class> [--version M.n.p]
    python -m caravan_rpc.describe check <module>:<Class>
    python -m caravan_rpc.describe format [--write] <file>
    python -m caravan_rpc.describe generate <file>.interface.json --out <directory>

``export`` writes the description of a ``@wagon(description=...)`` class to
the file its marker names. The first export creates the file and needs
``--version``; a later one keeps the file's version unless ``--version``
gives a new one. ``check`` makes the comparison the SDK makes before it
serves or calls, and prints the difference or the reader's diagnostic.
``format`` rewrites a file whose only faults are in its byte form, as the
conformance kit's ``describe format`` does. ``generate`` writes a typed
caller of the described interface into the directory, as
``<interface in snake case>_caller.py``, with the description beside it.

Exit status: ``0`` done; ``1`` the file or the code is at fault (the
diagnostic, the difference or the refused form is on standard error); ``2``
a usage error, a class that cannot be loaded, or a file that cannot be read
or written.

``export``, ``format --write`` and ``generate`` hold an exclusive lock on
``.caravan-description.lock`` in the directory they write to, from their
first read of the description to its replacement, so overlapping runs on one
file leave what one of them run after the other would leave. It is the lock
the Rust SDK's export and the conformance kit's formatter take, by the rule
in ``conformance/describe/README.md``. A command that cannot take it and has
something to write fails without writing.
"""

from __future__ import annotations

import argparse
import contextlib
import errno
import importlib
import json
import os
import secrets
import stat
import sys
import time
from collections.abc import Callable, Iterator
from dataclasses import dataclass
from typing import Any, TextIO

try:
    import fcntl as _fcntl
except ImportError:  # Windows
    _fcntl = None  # type: ignore[assignment]
try:
    import msvcrt as _msvcrt
except ImportError:  # everywhere but Windows
    _msvcrt = None  # type: ignore[assignment]

from . import _generate as _generator
from . import _interface
from ._description import Diagnostic, Version, digest_of, read, write
from ._description import format as format_bytes


class _Failed(Exception):
    """A command failed with ``status``; its message is already written."""

    def __init__(self, status: int) -> None:
        super().__init__(status)
        self.status = status


def _say(stream: TextIO, text: str) -> None:
    """Write one line; a stream that cannot take it is an I/O failure (status 2)."""
    try:
        stream.write(text + "\n")
        stream.flush()
    except (OSError, ValueError):
        raise _output_failed(stream) from None


def _output_failed(stream: Any) -> _Failed:
    # What could not be written stays buffered; point the descriptor at the
    # null device so the interpreter's last flush cannot change the status.
    try:
        null = os.open(os.devnull, os.O_WRONLY)
        os.dup2(null, stream.fileno())
        os.close(null)
    except (OSError, ValueError, AttributeError):
        pass
    _fail(2, "cannot write the output")
    return _Failed(2)


def _fail(status: int, text: str) -> _Failed:
    """Write ``text`` to standard error; a usage or I/O failure (2) is prefixed ``describe:``."""
    try:
        sys.stderr.write(f"describe: {text}\n" if status == 2 else f"{text}\n")
        sys.stderr.flush()
    except (OSError, ValueError):
        pass
    return _Failed(status)


def _load(target: str) -> type:
    module_name, sep, qualname = target.partition(":")
    if not sep or not module_name or not qualname:
        raise _fail(2, f"{target!r}: name the class as <module>:<Class>")
    try:
        found: Any = importlib.import_module(module_name)
    except Exception as exc:  # noqa: BLE001 — any import failure is reported
        raise _fail(2, f"cannot import {module_name}: {type(exc).__name__}: {exc}") from None
    for part in qualname.split("."):
        found = getattr(found, part, None)
        if found is None:
            raise _fail(2, f"{module_name} has no {qualname}")
    if not isinstance(found, type) or not getattr(found, "__caravan_wagon__", False):
        raise _fail(2, f"{target} is not a @wagon class")
    return found


def _described_path(cls: type) -> str:
    path = _interface.description_path(cls)
    if path is None:
        raise _fail(2, f'{cls.__name__} names no description: declare @wagon(description="<name>.interface.json")')
    return path


def _read_file(path: str) -> bytes | None:
    try:
        with open(path, "rb") as handle:
            return handle.read()
    except (FileNotFoundError, NotADirectoryError):
        return None
    except OSError as exc:
        raise _fail(2, f"cannot read {path}: {exc.strerror or exc}") from None


def _read_regular(path: str) -> bytes | None:
    """Read ``path`` for a command that writes: only a regular file, ``None`` if there is none."""
    found = _read_regular_status(path)
    return None if found is None else found[0]


def _read_regular_status(path: str) -> tuple[bytes, os.stat_result] | None:
    """The bytes of the regular file at ``path`` and what ``fstat`` says of the file they came from.

    ``None`` if there is no file. Anything else at the path (a directory, a
    FIFO, a socket, a device) is refused without being opened for reading: a
    FIFO would hold the command, and the lock, forever. ``O_NONBLOCK`` and a
    look at what was opened cover one put there after the first look. The
    bytes, the mode and the identity all come from the one descriptor, never
    from a second look at the path.

    At most the size ``fstat`` gave is read, and one byte more: a file that
    grew while it was read raises :class:`_Grew` (the command starts over),
    instead of being read for as long as it grows. A file that shrank reads
    short.
    """
    not_regular = f"cannot read {path}: not a regular file"
    try:
        if not stat.S_ISREG(os.stat(path).st_mode):
            raise _fail(2, not_regular)
        fd = os.open(path, os.O_RDONLY | getattr(os, "O_NONBLOCK", 0) | getattr(os, "O_BINARY", 0))
    except (FileNotFoundError, NotADirectoryError):
        return None
    except OSError as exc:
        raise _fail(2, f"cannot read {path}: {exc.strerror or exc}") from None
    try:
        opened = os.fstat(fd)
        if not stat.S_ISREG(opened.st_mode):
            raise _fail(2, not_regular)
        with os.fdopen(fd, "rb", closefd=False) as handle:
            data = handle.read(opened.st_size + 1)
    except OSError as exc:
        raise _fail(2, f"cannot read {path}: {exc.strerror or exc}") from None
    finally:
        os.close(fd)
    if len(data) > opened.st_size:
        raise _Grew(path)
    return data, opened


class _Grew(Exception):
    """The file at ``path`` grew while it was read: an attempt used, as for a file that changed."""

    def __init__(self, path: str) -> None:
        super().__init__(path)
        self.path = path


# --------------------------------------------------------------------------- #
# The description lock
# --------------------------------------------------------------------------- #

# The lock file, in the directory a command writes to. The Rust SDK's export
# and the conformance kit's formatter take the same one, by the rule in
# conformance/describe/README.md: whoever can replace the description can take
# it, by any spelling of the path, from any environment.
_LOCK_FILE = ".caravan-description.lock"

# How often a run that found its file changed under it starts over.
_ATTEMPTS = 8

# Private seams for the tests: called after a run has read the file (an
# export, once it knows the version); immediately before a file is replaced,
# after the second read (``generate``: before its first rename); once
# ``generate`` has read the description and built the caller, before it reads
# what --out holds; between ``generate``'s two renames (an ``OSError`` raised
# there is taken as the second rename's); each time the lock is found held by
# another run and this one is about to wait for it (the line on standard error
# is said only the first time); and after the lock was taken, before it is
# checked to be still the lock file.
_after_read: Callable[[], None] | None = None
_before_replace: Callable[[], None] | None = None
_before_copy: Callable[[], None] | None = None
_between_renames: Callable[[], None] | None = None
_lock_busy: Callable[[], None] | None = None
_lock_taken: Callable[[], None] | None = None


@dataclass
class _Lock:
    """The lock of one directory: held (``fd``) or not, and why not.

    ``missing``: the directory does not exist yet, so there is nothing to lock
    and nothing to read; a command about to write creates it, takes the lock
    there and starts over from its read.
    """

    path: str
    fd: int | None = None
    reason: str = ""
    missing: bool = False


def _refuse_lock_name(path: str) -> None:
    """Refuse (status 2) a path whose file name is the lock file's."""
    if os.path.basename(path) == _LOCK_FILE:
        raise _fail(2, f"cannot write {path}: {_LOCK_FILE} is the name of the description lock, not of a description")


def _lock_file_of(path: str) -> str:
    """The lock file for a file written at ``path``: in its directory as given."""
    return os.path.join(os.path.dirname(path) or ".", _LOCK_FILE)


def _open_lock_file(lock: str) -> tuple[int | None, str]:
    """Open the lock file, creating it if nothing is there; else ``None`` and the reason.

    Something other than a regular file at that name (a directory, a FIFO, a
    socket, a device) is not opened at all: opening a FIFO would wait forever.
    ``O_NONBLOCK`` and a second look at what was opened cover a FIFO put there
    after the first look.
    """
    try:
        found = os.stat(lock)
    except FileNotFoundError:
        found = None
    except OSError as exc:
        return None, exc.strerror or str(exc)
    if found is not None and not stat.S_ISREG(found.st_mode):
        return None, "not a regular file"
    quick = getattr(os, "O_NONBLOCK", 0)
    try:
        fd = os.open(lock, os.O_RDWR | os.O_CREAT | quick, 0o666)
    except PermissionError as denied:
        # Created by another user and not writable by this one: a read-only
        # descriptor takes the same lock. If there is none to open either,
        # the reason is the permission that was lacking.
        try:
            fd = os.open(lock, os.O_RDONLY | quick)
        except OSError:
            return None, denied.strerror or str(denied)
    except OSError as exc:
        return None, exc.strerror or str(exc)
    try:
        opened = os.fstat(fd)
    except OSError as exc:
        os.close(fd)
        return None, exc.strerror or str(exc)
    if not stat.S_ISREG(opened.st_mode):
        os.close(fd)
        return None, "not a regular file"
    if opened.st_size != 0:
        # No command writes to the lock file: one with bytes in it is something
        # else under that name (a description reached through a link, another
        # spelling on a file system that ignores case), and is never removed.
        os.close(fd)
        return None, "not an empty file"
    return fd, ""


def _say_waiting(lock: str) -> None:
    """Say once, on standard error, that this command waits for the lock."""
    try:
        sys.stderr.write(f"describe: waiting for {lock}: another process holds the lock\n")
        sys.stderr.flush()
    except (OSError, ValueError):
        pass


def _wait_windows(fd: int, lock: str) -> None:
    # Windows: lock the first byte; LK_LOCK gives up after about ten seconds,
    # so wait again for as long as another run holds it.
    os.lseek(fd, 0, os.SEEK_SET)
    try:
        _msvcrt.locking(fd, _msvcrt.LK_NBLCK, 1)
        return
    except OSError:
        _say_waiting(lock)
        if _lock_busy is not None:
            _lock_busy()
    while True:
        try:
            _msvcrt.locking(fd, _msvcrt.LK_LOCK, 1)
            return
        except OSError as exc:
            if exc.errno != getattr(errno, "EDEADLOCK", errno.EDEADLK):
                raise


def _take_lock(path: str) -> _Lock:
    """Take the lock of the directory ``path`` is written to, waiting for it without limit.

    A directory that does not exist yet is not locked (``missing``): there is
    nothing in it to read, and it is created only by a command about to write.
    """
    lock = _Lock(_lock_file_of(path))
    if not os.path.lexists(os.path.dirname(path) or "."):
        lock.missing = True
        return lock
    _acquire(lock)
    return lock


def _acquire(lock: _Lock) -> None:
    """Take ``lock`` in its directory, or record why it cannot be taken."""
    lock.missing = False
    if _fcntl is None and _msvcrt is None:
        lock.reason = "this platform has no file locking"
        return
    said = False
    while True:
        fd, lock.reason = _open_lock_file(lock.path)
        if fd is None:
            return
        try:
            if _fcntl is None:
                _wait_windows(fd, lock.path)
                lock.fd = fd
                return
            try:
                _fcntl.flock(fd, _fcntl.LOCK_EX | _fcntl.LOCK_NB)
            except BlockingIOError:
                if not said:
                    said = True
                    _say_waiting(lock.path)
                if _lock_busy is not None:
                    _lock_busy()
                _fcntl.flock(fd, _fcntl.LOCK_EX)
            if _lock_taken is not None:
                _lock_taken()
            # The holder removes the lock file as it gives the lock up: the file
            # locked must still be the one at the name, or another command may
            # hold a new one.
            mine = os.fstat(fd)
            try:
                now = os.stat(lock.path)
            except FileNotFoundError:
                now = None
            if now is not None and (now.st_dev, now.st_ino) == (mine.st_dev, mine.st_ino):
                lock.fd = fd
                return
            os.close(fd)
        except OSError as exc:
            os.close(fd)
            lock.reason = exc.strerror or str(exc)
            return
        except BaseException:
            os.close(fd)
            raise


def _drop_lock(lock: _Lock) -> None:
    """Give the lock up: remove the lock file, then close it (Windows: unlock and keep the file)."""
    if lock.fd is None:
        return
    fd, lock.fd = lock.fd, None
    try:
        if _fcntl is not None:
            with contextlib.suppress(OSError):
                os.unlink(lock.path)
        else:
            with contextlib.suppress(OSError):
                os.lseek(fd, 0, os.SEEK_SET)
                _msvcrt.locking(fd, _msvcrt.LK_UNLCK, 1)
    finally:
        os.close(fd)


@contextlib.contextmanager
def _destination_lock(path: str) -> Iterator[_Lock]:
    """Hold the lock for files written beside ``path`` over the block, on every way out.

    The system releases the lock when the process ends, however it ends; a
    killed command leaves the lock file behind, empty and unlocked. When the
    lock cannot be taken the block still runs, to find out whether there is
    anything to write: ``_write_file`` refuses to replace a file without it.
    """
    lock = _take_lock(path)
    try:
        yield lock
    finally:
        _drop_lock(lock)


# --------------------------------------------------------------------------- #
# Replacing a file
# --------------------------------------------------------------------------- #


def _refuse_unwritable(path: str) -> None:
    """Fail (status 2) if ``path`` is a file this process may not open for writing.

    Called once a command has decided to replace the file: a rename would
    replace a read-only file all the same; the file's permissions are honored
    instead. A command with nothing to write does not ask. Only an existing
    regular file is tried (opened for writing without truncation, closed at
    once); a missing one is created.
    """
    try:
        if not stat.S_ISREG(os.stat(path).st_mode):
            return
        fd = os.open(path, os.O_WRONLY | getattr(os, "O_NONBLOCK", 0))
    except (FileNotFoundError, NotADirectoryError):
        return
    except OSError as exc:
        raise _fail(2, f"cannot write {path}: {exc.strerror or exc}") from None
    os.close(fd)


_CAP_FOWNER = 3


def _fowner_in(status: str) -> bool | None:
    """Whether ``CapEff`` in the text of ``/proc/self/status`` holds ``CAP_FOWNER``; ``None`` if it is not there."""
    for line in status.splitlines():
        name, _, value = line.partition(":")
        if name == "CapEff":
            try:
                return bool(int(value.strip(), 16) >> _CAP_FOWNER & 1)
            except ValueError:
                return None
    return None


def _may_override_sticky() -> bool:
    """Whether this process may replace or remove another user's entry in a sticky directory.

    On Linux the effective capability ``CAP_FOWNER`` decides, read from
    ``/proc/self/status``; where that cannot be read, being root.
    """
    try:
        with open("/proc/self/status", encoding="ascii", errors="replace") as handle:
            found = _fowner_in(handle.read())
    except OSError:
        found = None
    if found is not None:
        return found
    return getattr(os, "geteuid", lambda: -1)() == 0


def _sticky_blocks(path: str) -> bool:
    """Whether the sticky bit keeps this process from renaming over, or removing, the entry at ``path``.

    In a directory with the sticky bit, an entry another user owns may be
    replaced only by its owner, the directory's owner or a process with
    ``CAP_FOWNER``. The entry itself is asked (``lstat``), whatever it leads to.
    """
    geteuid = getattr(os, "geteuid", None)
    if geteuid is None:
        return False
    try:
        entry = os.lstat(path)
        directory = os.stat(os.path.dirname(path) or ".")
    except OSError:
        return False
    me = geteuid()
    return bool(directory.st_mode & stat.S_ISVTX) and me not in (entry.st_uid, directory.st_uid) and not _may_override_sticky()


def _refuse_sticky(path: str) -> None:
    """Fail (status 2) if the entry at ``path`` is one the sticky bit keeps this process from renaming over.

    A refusal the system makes that this check does not foresee is still
    undone by the put-back.
    """
    if _sticky_blocks(path):
        raise _fail(
            2,
            f"cannot write {path}: it belongs to another user in a directory where only its owner may replace it "
            "(the sticky bit); nothing was written",
        )


# ``expected`` of a write that replaces the file whatever it holds.
_UNCHECKED: Any = object()


def _temporary_beside(directory: str, mode: int) -> tuple[int, str]:
    """A new, empty file ``.<random>.tmp`` in ``directory``, open for writing, created with ``mode``.

    The directory is the one the system resolves: ``tempfile`` would clean it
    up lexically, and ``link/..`` would lose the link.
    """
    real = os.path.realpath(directory)
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_BINARY", 0)
    while True:
        temporary = os.path.join(real, f".{secrets.token_hex(8)}.tmp")
        try:
            return os.open(temporary, flags, mode), temporary
        except FileExistsError:
            continue


def _ready(path: str, lock: _Lock) -> bool:
    """Whether a command that has something to write, ``path`` first, may write it now.

    Only under ``lock``: without it nothing is written and the command fails.
    When the directory did not exist, it is created, the lock taken in it, and
    the result is ``False``: the command starts over from its read under the
    lock.
    """
    if lock.missing:
        directory = os.path.dirname(path) or "."
        try:
            os.makedirs(directory, exist_ok=True)
        except OSError as exc:
            raise _fail(2, f"cannot write {path}: {exc.strerror or exc}") from None
        _acquire(lock)
        if lock.fd is not None:
            return False
    if lock.fd is None:
        raise _fail(
            2,
            f"cannot write {path}: the description lock {lock.path} could not be taken ({lock.reason}); "
            "nothing was written",
        )
    return True


def _prepare(path: str, data: bytes, *, bits: int | None = None) -> str:
    """A new temporary file beside ``path`` that holds ``data`` with the mode ``path`` is to have; its name.

    The temporary file never holds the bytes with permissions broader than the
    file's: for an existing file it is created ``0o600`` and given the file's
    nine permission bits before anything is written; for a new one it is
    created ``0o666`` less the umask, the mode a plain ``open(path, "w")``
    gives, which is its final mode. ``bits`` narrows the mode further (a copy
    of a description has no permission bit the description does not have).
    """
    try:
        try:
            kept: int | None = os.stat(path).st_mode & 0o777
        except (FileNotFoundError, NotADirectoryError):
            kept = None
        if bits is not None:
            kept = bits & 0o777 if kept is None else kept & bits
        fd, temporary = _temporary_beside(os.path.dirname(path) or ".", 0o600 if kept is not None else 0o666)
    except OSError as exc:
        raise _fail(2, f"cannot write {path}: {exc.strerror or exc}") from None
    try:
        with os.fdopen(fd, "wb") as handle:
            if kept is not None:
                if hasattr(os, "fchmod"):
                    os.fchmod(handle.fileno(), kept)
                else:  # Windows before Python 3.13: only the read-only bit applies
                    os.chmod(temporary, kept)
            handle.write(data)
    except BaseException as exc:
        with contextlib.suppress(OSError):
            os.unlink(temporary)
        if isinstance(exc, OSError):
            raise _fail(2, f"cannot write {path}: {exc.strerror or exc}") from None
        raise
    return temporary


def _write_file(path: str, data: bytes, lock: _Lock, *, expected: bytes | None = _UNCHECKED) -> bool:
    """Replace ``path`` with ``data`` in one step, so a failed write leaves the old file.

    ``False`` when the command must start over from its read (see
    :func:`_ready`). A file the process may not open for writing is not
    replaced. With ``expected``, the file is read again just before it is
    replaced; if it no longer holds ``expected`` (``None``: no file), nothing
    is written and the result is ``False``. After the replacement the file's
    modification time is set to now: the bytes were written before the
    rename, and a build that started in between must not find the file older
    than itself.
    """
    if not _ready(path, lock):
        return False
    _refuse_unwritable(path)
    temporary = _prepare(path, data)
    replaced = False
    try:
        if expected is not _UNCHECKED and _read_regular(path) != expected:
            return False
        if _before_replace is not None:
            _before_replace()
        os.replace(temporary, path)
        replaced = True
    except _Grew:
        return False
    except OSError as exc:
        raise _fail(2, f"cannot write {path}: {exc.strerror or exc}") from None
    finally:
        if not replaced:
            with contextlib.suppress(OSError):
                os.unlink(temporary)
    with contextlib.suppress(OSError):
        os.utime(path)
    return True


def _kept_changing(path: str) -> _Failed:
    return _fail(2, f"cannot write {path}: the file kept changing while it was read; nothing was written")


# --------------------------------------------------------------------------- #
# Commands
# --------------------------------------------------------------------------- #


def _export(args: argparse.Namespace) -> int:
    cls = _load(args.target)
    path = _described_path(cls)
    _refuse_lock_name(path)
    with _destination_lock(path) as lock:
        for _ in range(_ATTEMPTS):
            try:
                data = _read_regular(path)
            except _Grew:
                continue
            version = args.version
            if data is not None:
                try:
                    current = read(data)
                except Diagnostic as diagnostic:
                    raise _fail(
                        1,
                        f"{_interface.spell_diagnostic(path, diagnostic)}\nthe file's version cannot be kept: "
                        f"fix it (a fault of the byte form: format --write {path}), or remove it and "
                        "export with --version",
                    ) from None
                if current.name != cls.__name__:
                    raise _fail(1, f"{path} describes {current.name}, not {cls.__name__}")
                if version is None:
                    version = str(current.version)
            elif version is None:
                raise _fail(2, f"{path} does not exist yet: the first export needs --version M.n.p")
            if _after_read is not None:
                _after_read()
            try:
                Version.parse(version)
            except ValueError as exc:
                raise _fail(2, f"--version: {exc}") from None
            try:
                produced = write(_interface.export(cls, version))
            except _interface.ExportError as exc:
                raise _fail(1, str(exc)) from None
            identity = f"{cls.__name__}@{version}"
            if produced == data:
                _say(sys.stdout, f"unchanged {path} {identity} {digest_of(produced)}")
                return 0
            # A version kept from the file holds only while the file is the one
            # it was read from: a writer that does not take the lock may have
            # replaced it since.
            if _write_file(path, produced, lock, expected=data if args.version is None else _UNCHECKED):
                _say(sys.stdout, f"wrote {path} {identity} {digest_of(produced)}")
                return 0
    raise _kept_changing(path)


def _check(args: argparse.Namespace) -> int:
    cls = _load(args.target)
    _described_path(cls)
    comparison = _interface.compare(cls)
    assert comparison is not None
    if comparison.code is not None:
        raise _fail(1, f"{comparison.code}: {comparison.interface}: {comparison.detail}")
    described = comparison.described
    assert described is not None
    _say(sys.stdout, f"{described.identity} {described.digest} {comparison.path}")
    return 0


def _formatted(path: str, *, writing: bool = False) -> tuple[bytes, bytes]:
    """The bytes of the file at ``path`` and their exact form (``writing``: a regular file only)."""
    data = _read_regular(path) if writing else _read_file(path)
    if data is None:
        raise _fail(2, f"cannot read {path}: no such file")
    try:
        return data, format_bytes(data)
    except Diagnostic as diagnostic:
        raise _fail(1, _interface.spell_diagnostic(path, diagnostic)) from None


def _format(args: argparse.Namespace) -> int:
    path = args.file
    if not args.write:
        _, produced = _formatted(path)
        try:
            sys.stdout.buffer.write(produced)
            sys.stdout.buffer.flush()
        except (OSError, ValueError):
            raise _output_failed(sys.stdout) from None
        return 0
    _refuse_lock_name(path)
    with _destination_lock(path) as lock:
        for _ in range(_ATTEMPTS):
            try:
                data, produced = _formatted(path, writing=True)
            except _Grew:
                continue
            if _after_read is not None:
                _after_read()
            # The rewrite is computed from these bytes alone: it holds only
            # while the file still holds them.
            if produced == data:
                return 0
            if _write_file(path, produced, lock, expected=data):
                return 0
    raise _kept_changing(path)


def _same_file(one: str, other: str) -> bool:
    try:
        return os.path.samefile(one, other)
    except OSError:
        return False


class _Members(dict[str, Any]):
    """A JSON object, with the names that appear in it more than once."""

    twice: set[str]


def _members(pairs: list[tuple[str, Any]]) -> _Members:
    found = _Members()
    found.twice = set()
    for name, value in pairs:
        if name in found:
            found.twice.add(name)
        found[name] = value
    return found


def _no_constant(name: str) -> Any:
    raise ValueError(f"{name} is not JSON")


def _kept_identity(data: bytes) -> tuple[str | None, Version] | None:
    """The interface name and the version a file keeps, by the kept-version rule; ``None`` if unreadable.

    One leading byte-order mark is skipped; the rest must be one JSON object
    with exactly one top-level ``version`` string, a version of three numeric
    components. The name is the top-level ``name`` string, if there is exactly
    one.
    """
    if data.startswith(b"\xef\xbb\xbf"):
        data = data[3:]
    try:
        value = json.loads(data.decode("utf-8"), object_pairs_hook=_members, parse_constant=_no_constant)
    except (ValueError, RecursionError):
        return None
    if not isinstance(value, _Members) or "version" in value.twice or not isinstance(value.get("version"), str):
        return None
    try:
        version = Version.parse(value["version"])
    except ValueError:
        return None
    name = value.get("name")
    return (name if isinstance(name, str) and "name" not in value.twice else None), version


def _order(version: Version) -> tuple[int, int, int]:
    return version.major, version.minor, version.patch


def _refuse_to_replace_copy(copy: str, held: bytes, described: Any) -> None:
    """Refuse (status 2) to put ``described`` over a copy that is newer, of another interface, or unreadable."""
    identity = f"{described.name}@{described.version}"
    advice = "nothing was written: remove that file or choose another --out"
    kept = _kept_identity(held)
    if kept is None:
        raise _fail(2, f"cannot write {copy}: its version cannot be read, so {identity} may not replace it; {advice}")
    name, version = kept
    if name is None:
        raise _fail(
            2, f"cannot write {copy}: it holds version {version} of an interface whose name cannot be read, not {identity}; {advice}"
        )
    if name != described.name:
        raise _fail(2, f"cannot write {copy}: it holds {name}@{version}, another interface than {identity}; {advice}")
    if _order(version) > _order(described.version):
        raise _fail(2, f"cannot write {copy}: it holds {name}@{version}, newer than {identity}; {advice}")


def _identity(path: str) -> tuple[int, int] | None:
    try:
        found = os.stat(path)
    except OSError:
        return None
    return found.st_dev, found.st_ino


@dataclass
class _Step:
    """One file ``generate`` replaces: its new bytes, what it held when read, and the files made for it."""

    path: str
    data: bytes
    held: bytes | None  # the bytes read through the name; ``None`` also for a link that leads nowhere
    existed: bool  # whether there was an entry at the name, asked of the entry itself
    bits: int | None = None
    temporary: str | None = None  # holds ``data``, renamed over ``path``
    restore: str | None = None  # the old entry, renamed back if a later step fails
    kept: str = ""  # how: "same" (a hard link to the entry), "link" (a new symbolic link), "bytes"
    tried: bool = False  # putting it back was tried


def _renamed(step: _Step) -> bool:
    """Whether ``step``'s rename happened: read from the directory, which an interrupt cannot leave unsaid."""
    return step.temporary is not None and not os.path.lexists(step.temporary)


def _halfway(steps: list[_Step]) -> bool:
    """Whether the first rename stands and the second has not happened."""
    return len(steps) > 1 and _renamed(steps[0]) and not _renamed(steps[1])


def _aside(directory: str, make: Callable[[str], None]) -> str | None:
    """A new name ``.<random>.tmp`` in ``directory`` that ``make`` created; ``None`` if it cannot."""
    while True:
        aside = os.path.join(directory, f".{secrets.token_hex(8)}.tmp")
        try:
            make(aside)
        except FileExistsError:
            continue
        except (OSError, NotImplementedError):
            return None
        return aside


def _keep_aside(step: _Step) -> None:
    """Keep the entry ``step`` replaces under a temporary name beside it, to be renamed back if need be.

    The entry itself, whatever it is: a hard link to it (on Linux a symbolic
    link is linked, not followed), the same entry with its owner, times and
    inode. Where the file system refuses one, a symbolic link is kept as a new
    one with the same target, and a regular file as a new file with its bytes
    and permission bits.
    """
    directory = os.path.realpath(os.path.dirname(step.path) or ".")
    aside = _aside(directory, lambda name: os.link(step.path, name, follow_symlinks=False))
    if aside is not None:
        step.restore, step.kept = aside, "same"
        return
    try:
        target = os.readlink(step.path) if os.path.islink(step.path) else None
    except OSError as exc:
        raise _fail(2, f"cannot write {step.path}: {exc.strerror or exc}") from None
    if target is not None:
        pointing: str = target
        aside = _aside(directory, lambda name: os.symlink(pointing, name))
        if aside is None:
            raise _fail(2, f"cannot write {step.path}: the symbolic link there could not be kept aside; nothing was written")
        step.restore, step.kept = aside, "link"
        return
    if step.held is None:
        raise _fail(2, f"cannot write {step.path}: what is there could not be kept aside; nothing was written")
    step.restore, step.kept = _prepare(step.path, step.held), "bytes"


def _put_back(step: _Step) -> str | None:
    """Undo ``step``'s rename: the old entry again, or none if there was none; why not, if it failed."""
    step.tried = True
    try:
        if step.restore is not None:
            os.replace(step.restore, step.path)
            if step.kept == "bytes":
                with contextlib.suppress(OSError):
                    os.utime(step.path)
        else:
            os.unlink(step.path)
    except OSError as exc:
        return exc.strerror or str(exc)
    return None


def _discard(steps: list[_Step]) -> None:
    """Remove what was made for ``steps`` and not renamed into place.

    While the first rename stands and the second has not happened, the old
    file kept aside is never removed: it is put back, if that was not tried
    yet (an interrupt cut it short), else left where it is.
    """
    keep = None
    if _halfway(steps):
        if not steps[0].tried:
            _put_back(steps[0])
        keep = steps[0].restore
    for step in steps:
        for leftover in (step.temporary, step.restore):
            if leftover is not None and leftover != keep and not (leftover == step.temporary and _renamed(step)):
                with contextlib.suppress(OSError):
                    os.unlink(leftover)


def _undone(first: _Step, failed: str | None) -> str:
    """What became of the first file once a later rename did not happen; ``failed``: why it was not undone."""
    if failed is None:
        if not first.existed:
            return f"{first.path} was removed again, nothing was written"
        if first.kept == "same":
            return f"{first.path} was put back, nothing was written"
        if first.kept == "link":
            return f"{first.path} was put back as a new symbolic link to the same target, nothing was written"
        return f"{first.path} was put back with its old bytes and permission bits, nothing was written"
    if not first.existed:
        return f"the new {first.path} could not be removed again ({failed}); nothing else was written"
    return (
        f"{first.path} could not be put back ({failed}); the old one is kept as {first.restore}, and the caller "
        f"in {os.path.dirname(first.path) or '.'} refuses to connect until generate is run again"
    )


def _later_than(path: str) -> int:
    """The modification time (ns) for a file about to replace ``path``: now, and a later whole second than it.

    Python's bytecode, and any cache that knows a file by its modification
    time in whole seconds and its size, takes a file whose time stays within
    the same second, at the same size, for the one it compiled; the time of a
    regenerated file only moves forward, by at least a second.
    """
    now = time.time_ns()
    try:
        old = os.stat(path).st_mtime_ns
    except OSError:
        return now
    return max(now, (old // 1_000_000_000 + 1) * 1_000_000_000)


def _publish(steps: list[_Step]) -> None:
    """Rename each prepared file over its destination, in order.

    Each file is given its modification time before its rename (a later whole
    second than the file it replaces, see :func:`_later_than`), and after it
    no earlier time than that and now.

    If anything stops the renames after the first (a failed rename, an
    interrupt), the first is undone before the command fails or the
    interrupt goes on: nothing is left renamed unless every rename happened.
    Which renames happened is read from the directory, so an interrupt that
    lands just after a rename, before anything could note it, is no gap.
    """
    if _before_replace is not None:
        _before_replace()
    first = steps[0]
    try:
        for index, step in enumerate(steps):
            assert step.temporary is not None
            if index and _between_renames is not None:
                _between_renames()
            when = _later_than(step.path)
            with contextlib.suppress(OSError):
                os.utime(step.temporary, ns=(when, when))
            os.replace(step.temporary, step.path)
            after = max(time.time_ns(), when)
            with contextlib.suppress(OSError):
                os.utime(step.path, ns=(after, after))
    except BaseException as exc:
        stopped = next((step for step in steps if not _renamed(step)), None)
        if stopped is None or stopped is first:
            if isinstance(exc, OSError):
                raise _fail(2, f"cannot write {first.path}: {exc.strerror or exc}") from None
            raise
        said = _undone(first, _put_back(first))
        if isinstance(exc, OSError):
            raise _fail(2, f"cannot write {stopped.path}: {exc.strerror or exc}; {said}") from None
        try:
            sys.stderr.write(f"describe: {stopped.path} was not written; {said}\n")
            sys.stderr.flush()
        except (OSError, ValueError):
            pass
        raise


def _generate(args: argparse.Namespace) -> int:
    path = args.file
    file_name = os.path.basename(path)
    _refuse_lock_name(path)
    if not file_name.endswith(_generator.SUFFIX) or file_name == _generator.SUFFIX:
        raise _fail(2, f"{path}: a description file's name ends in {_generator.SUFFIX!r}")
    copy = os.path.join(args.out, file_name)
    steps: list[_Step] = []
    # The lock of the directory written to, taken before the description is
    # read: when the description is in that directory, a command that replaces
    # it waits until the caller and the copy are written from one snapshot.
    inside = _same_file(os.path.dirname(path) or ".", args.out)
    changing = copy
    with _destination_lock(copy) as lock:
        for _ in range(_ATTEMPTS):
            steps = []
            try:
                # One read, wherever the description is: only a regular file,
                # never waiting on a pipe; its bytes, its mode and its identity
                # all come from the one descriptor.
                source = _read_regular_status(path)
                if source is None:
                    raise _fail(2, f"cannot read {path}: no such file")
                data, found = source
                try:
                    described = read(data)
                except Diagnostic as diagnostic:
                    raise _fail(1, _interface.spell_diagnostic(path, diagnostic)) from None
                text = _generator.generate(described, data, file_name).encode("utf-8")
                module = os.path.join(args.out, _generator.module_name(described) + ".py")
                if _before_copy is not None:
                    _before_copy()
                # What --out holds. The description generated beside itself is
                # not copied over itself; an identical copy is nothing to write;
                # a newer one, another interface's or one whose version cannot
                # be read is not replaced.
                itself = inside or (found.st_ino != 0 and _identity(copy) == (found.st_dev, found.st_ino))
                held = data if itself else _read_regular(copy)
                present = _read_regular(module)
                if held != data:
                    if held is not None:
                        _refuse_to_replace_copy(copy, held, described)
                    # No permission bit the description it copies does not have.
                    steps.append(_Step(copy, data, held, os.path.lexists(copy), bits=found.st_mode & 0o777))
                if present != text:
                    steps.append(_Step(module, text, present, os.path.lexists(module)))
                if not steps:
                    break
                if not _ready(steps[0].path, lock):
                    continue
                # Whether an entry is there is asked of the entry: a symbolic
                # link that leads nowhere reads as nothing, and is something.
                there = {step.path: step.existed for step in steps}
                for step in steps:
                    _refuse_unwritable(step.path)
                    _refuse_sticky(step.path)
                # Both files are made before either is renamed, and the copy goes
                # first: a command killed between the renames leaves the new
                # description beside the old caller, whose digest no longer
                # agrees, so the caller refuses to connect instead of naming a
                # wrong version.
                try:
                    for step in steps:
                        step.temporary = _prepare(step.path, step.data, bits=step.bits)
                    if len(steps) > 1 and steps[0].existed:
                        _keep_aside(steps[0])
                    if (
                        _read_regular(copy) != held
                        or _read_regular(module) != present
                        or any(os.path.lexists(name) != existed for name, existed in there.items())
                    ):
                        continue
                    _publish(steps)
                finally:
                    _discard(steps)
            except _Grew as grew:
                changing = grew.path
                continue
            break
        else:
            raise _kept_changing(changing)
    written = {step.path for step in steps}
    said = "wrote" if module in written else "unchanged"
    _say(sys.stdout, f"{said} {module} {described.identity} {described.digest}")
    return 0


# Each subcommand: (handler, help, how its arguments are declared).
COMMANDS: dict[str, tuple[Callable[[argparse.Namespace], int], str, Callable[[argparse.ArgumentParser], None]]] = {
    "export": (
        _export,
        "write the description of a @wagon class to the file its marker names",
        lambda p: (
            p.add_argument("target", metavar="<module>:<Class>"),
            p.add_argument("--version", metavar="M.n.p", help="the version; needed by the first export"),
        ),
    ),
    "check": (
        _check,
        "compare a @wagon class with its committed description",
        lambda p: p.add_argument("target", metavar="<module>:<Class>"),
    ),
    "format": (
        _format,
        "rewrite a file whose only faults are in its byte form",
        lambda p: (
            p.add_argument("--write", action="store_true", help="rewrite the file in place"),
            p.add_argument("file"),
        ),
    ),
    "generate": (
        _generate,
        "write a typed caller module and its description into a directory",
        lambda p: (
            p.add_argument("file", metavar="<file>.interface.json"),
            p.add_argument("--out", required=True, metavar="<directory>", help="where the module and the description go"),
        ),
    ),
}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="python -m caravan_rpc.describe",
        description="Export, check and format Caravan interface descriptions.",
    )
    commands = parser.add_subparsers(dest="command", required=True, metavar="{" + ",".join(COMMANDS) + "}")
    for name, (_, help_text, declare) in COMMANDS.items():
        declare(commands.add_parser(name, help=help_text))
    args = parser.parse_args(argv)
    try:
        return COMMANDS[args.command][0](args)
    except _Failed as failed:
        return failed.status


if __name__ == "__main__":
    raise SystemExit(main())
