"""Overlapping ``describe export``, ``format --write`` and ``generate`` runs on one file.

The file the runs leave is one that some serial order of them would leave.
Each run holds an exclusive lock on ``.caravan-description.lock`` in the
directory it writes to, from its first read of the description to its
replacement, and removes the lock file as it gives the lock up; the lock is
the one the Rust SDK's export and the conformance kit's formatter take, by the
rule in ``conformance/describe/README.md``. A run that cannot take the lock
writes nothing: with something to write it fails. A run whose result depends
on the bytes it read (an export that keeps the file's version, a format) reads
the file again just before replacing it and starts over if it changed.

The tests pause a run inside that section through the module's private
seams, then start another run and wait until it either ends or reports that
it waits for the lock; nothing here sleeps.
"""

from __future__ import annotations

import enum
import errno
import importlib
import importlib.machinery
import importlib.util
import json
import os
import pathlib
import py_compile
import re
import shutil
import signal
import stat
import struct
import subprocess
import sys
import tempfile
import threading
import uuid
import zipfile
from collections.abc import Callable, Iterator
from dataclasses import dataclass
from types import ModuleType
from typing import Any

import pytest
from interface_support import COMMITTED, REPO, Stub

from caravan_rpc import _generate, _interface, _registry, describe, wagon
from caravan_rpc._description import read, write

fcntl = pytest.importorskip("fcntl", reason="the lock tests take flock locks of their own")

# A bound on a wait that ends at once when the code is right; never a pause.
WAIT = 60

LOCK = ".caravan-description.lock"
HELPER = os.path.join(REPO, "conformance", "drivers", "python", "describe_paused.py")

MODULE = '''
from __future__ import annotations

import typing

from caravan_rpc import wagon


class _Add:
    def add(self, text: str, pinned: bool = False) -> int: ...


class _Count(_Add):
    def count(self) -> int: ...


class _Refused(_Add):
    def bad(self, a: typing.List) -> None: ...


class _Other:
    def ping(self) -> None: ...


Old = wagon(description="out/notes.interface.json")(type("Notes", (_Add,), {}))
Notes = wagon(description="out/notes.interface.json")(type("Notes", (_Count,), {}))
Refused = wagon(description="out/notes.interface.json")(type("Notes", (_Refused,), {}))
Other = wagon(description="out/notes.interface.json")(type("Other", (_Other,), {}))
Elsewhere = wagon(description="elsewhere/other.interface.json")(type("Other", (_Other,), {}))
'''

# Runs one command in a process of its own. Roles:
#   go             no pause
#   trace          prints ``read`` once the command has read the file
#   pause          prints ``paused`` after the read, then waits for a line
#   pause-replace  the same, immediately before the replacement
#   pause-copy     the same, once ``generate`` has read its description,
#                  before it reads what --out holds
#   pause-between  the same, between ``generate``'s two renames
#   fail-between   fails ``generate``'s second rename (an I/O error)
#   grow           prints ``fstat`` each time the command has asked the size
#                  of the file $GROW, then waits for a line
#   taken        prints ``taken`` each time it has the lock, before checking
#                  it is still the lock file, pausing the first time; ``read``
#   mode           prints ``mode <octal>``: the temporary file's mode when it
#                  first holds bytes
#   crowd          appends ``in`` and ``out`` lines to the file $CROWD_LOG
# Every role prints ``waiting`` each time it finds the lock held.
DRIVER = '''
import os
import stat
import sys

from caravan_rpc import describe

role = sys.argv[1]
paused = False


def pause() -> None:
    global paused
    if not paused:
        paused = True
        print("paused", flush=True)
        sys.stdin.readline()


def trace() -> None:
    print("read", flush=True)


def busy() -> None:
    print("waiting", flush=True)


def taken() -> None:
    global paused
    print("taken", flush=True)
    if not paused:
        paused = True
        sys.stdin.readline()


def log(word: str) -> None:
    with open(os.environ["CROWD_LOG"], "a") as handle:
        handle.write(f"{word} {os.getpid()}\\n")


if role == "pause":
    describe._after_read = pause
elif role == "pause-replace":
    describe._before_replace = pause
elif role == "pause-copy":
    describe._before_copy = pause
elif role == "pause-between":
    describe._between_renames = pause
elif role == "fail-between":

    def fail() -> None:
        raise OSError(5, os.strerror(5))

    describe._between_renames = fail
elif role == "grow":
    plain_fstat = os.fstat
    grown = os.path.realpath(os.environ["GROW"])

    def fstat(fd):
        found = plain_fstat(fd)
        try:
            target = os.readlink(f"/proc/self/fd/{fd}")
        except OSError:
            target = None
        if target == grown:
            print("fstat", flush=True)
            sys.stdin.readline()
        return found

    os.fstat = fstat
elif role == "trace":
    describe._after_read = trace
elif role == "taken":
    describe._lock_taken = taken
    describe._after_read = trace
elif role == "crowd":
    describe._after_read = lambda: log("in")
    describe._before_replace = lambda: log("out")
elif role == "mode":
    plain = os.fdopen

    def fdopen(fd, *args, **kwargs):
        handle = plain(fd, *args, **kwargs)
        first = handle.write

        def write(data):
            print(f"mode {stat.S_IMODE(os.fstat(fd).st_mode):o}", flush=True)
            return first(data)

        handle.write = write
        return handle

    os.fdopen = fdopen
describe._lock_busy = busy
sys.exit(describe.main(sys.argv[2:]))
'''

# Holds an exclusive flock on the file named on the command line until a line arrives.
HOLDER = '''
import fcntl, os, sys

fd = os.open(sys.argv[1], os.O_RDWR | os.O_CREAT, 0o666)
fcntl.flock(fd, fcntl.LOCK_EX)
print("held", flush=True)
sys.stdin.readline()
'''


@dataclass
class Notes:
    """A module of described wagons in a directory of its own, and the description's path."""

    root: str
    name: str
    module: ModuleType
    path: str
    monkeypatch: pytest.MonkeyPatch
    seed: bytes = b""

    @property
    def lock(self) -> str:
        return os.path.join(self.root, "out", LOCK)

    def args(self, cls: str, *rest: str) -> list[str]:
        return ["export", f"{self.name}:{cls}", *rest]

    def at(self, cls: str, version: str) -> bytes:
        return write(_interface.export(getattr(self.module, cls), version))

    def content(self) -> bytes | None:
        try:
            with open(self.path, "rb") as handle:
                return handle.read()
        except FileNotFoundError:
            return None

    def put(self, data: bytes | None) -> None:
        """A plain write, taking no lock."""
        if data is None:
            os.remove(self.path)
            return
        with open(self.path, "wb") as handle:
            handle.write(data)

    def beside(self) -> list[str]:
        return sorted(os.listdir(os.path.dirname(self.path)))


@pytest.fixture
def notes(tmp_path, monkeypatch: pytest.MonkeyPatch) -> Iterator[Notes]:
    name = f"notes_{uuid.uuid4().hex}"
    (tmp_path / f"{name}.py").write_text(MODULE)
    (tmp_path / "driver.py").write_text(DRIVER)
    (tmp_path / "holder.py").write_text(HOLDER)
    monkeypatch.syspath_prepend(str(tmp_path))
    for seam in ("_after_read", "_before_replace", "_before_copy", "_between_renames", "_lock_busy", "_lock_taken"):
        monkeypatch.setattr(describe, seam, None)
    before = set(_registry.wagon_classes())
    module = importlib.import_module(name)
    setup = Notes(
        root=str(tmp_path),
        name=name,
        module=module,
        path=str(tmp_path / "out" / "notes.interface.json"),
        monkeypatch=monkeypatch,
    )
    assert describe.main(setup.args("Old", "--version", "2.0.0")) == 0
    setup.seed = setup.content() or b""
    try:
        yield setup
    finally:
        with _registry._lock:
            for cls in set(_registry._wagons) - before:
                del _registry._wagons[cls]
            _registry._bump()
        sys.modules.pop(name, None)


def _lock_is_free(lock: str) -> bool:
    """Whether nobody holds the lock file ``lock`` (it is not created when absent)."""
    try:
        fd = os.open(lock, os.O_RDONLY)
    except FileNotFoundError:
        return True
    try:
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return False
        fcntl.flock(fd, fcntl.LOCK_UN)
        return True
    finally:
        os.close(fd)


def _lock_message(path: str, reason: str) -> str:
    lock = os.path.join(os.path.dirname(path), LOCK)
    return f"describe: cannot write {path}: the description lock {lock} could not be taken ({reason}); nothing was written\n"


# --------------------------------------------------------------------------- #
# Processes
# --------------------------------------------------------------------------- #


def _start(
    cwd: str, script: str, *argv: str, env: dict[str, str] | None = None, preexec: Callable[[], None] | None = None
) -> subprocess.Popen[str]:
    return subprocess.Popen(
        [sys.executable, script, *argv],
        cwd=cwd,
        env=dict(os.environ, PYTHONDONTWRITEBYTECODE="1", **(env or {})),
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        preexec_fn=preexec,
    )


def _driver(notes: Notes, role: str, *argv: str, env: dict[str, str] | None = None) -> subprocess.Popen[str]:
    return _start(notes.root, os.path.join(notes.root, "driver.py"), role, *argv, env=env)


def _line(process: subprocess.Popen[str]) -> str:
    assert process.stdout is not None
    return process.stdout.readline().strip()


def _finish(process: subprocess.Popen[str], text: str = "") -> tuple[str, str]:
    """Send ``text``, then wait for the end and read the rest; a second call only waits."""
    if process.stdout is not None and process.stdout.closed:
        process.wait(timeout=WAIT)
        return "", ""
    if process.poll() is None and process.stdin is not None and not process.stdin.closed:
        try:
            process.stdin.write(text)
            process.stdin.flush()
        except (BrokenPipeError, OSError):
            pass
    return process.communicate(timeout=WAIT)


@dataclass
class Holder:
    process: subprocess.Popen[str]

    def release(self) -> None:
        if self.process.poll() is None:
            _finish(self.process, "\n")


def _hold(notes: Notes, lock: str) -> Holder:
    holder = Holder(_start(notes.root, os.path.join(notes.root, "holder.py"), lock))
    assert _line(holder.process) == "held"
    return holder


# --------------------------------------------------------------------------- #
# Where the lock file is: the description's directory, by any spelling
# --------------------------------------------------------------------------- #


def _inner_link(root: str) -> str:
    """``root/elsewhere/inner/../out``, where ``inner`` is a link to ``root/sub``.

    The system takes ``inner/..`` to ``root`` (the parent of where the link
    leads), so the path names ``root/out``; read lexically it would name
    ``root/elsewhere/out``.
    """
    os.makedirs(os.path.join(root, "sub"), exist_ok=True)
    os.makedirs(os.path.join(root, "elsewhere"), exist_ok=True)
    os.symlink(os.path.join(root, "sub"), os.path.join(root, "elsewhere", "inner"))
    return os.path.join(root, "elsewhere", "inner", "..", "out")


def _spelling(root: str, how: str) -> str:
    """A spelling of ``root/out``."""
    if how == "absolute":
        return os.path.join(root, "out")
    if how == "relative":
        return "out"
    if how == "sub/..":
        os.makedirs(os.path.join(root, "sub2"))
        return os.path.join(root, "sub2", "..", "out")
    if how == "link":
        os.symlink(os.path.join(root, "out"), os.path.join(root, "out-link"))
        return os.path.join(root, "out-link")
    if how == "inner/..":
        return _inner_link(root)
    raise AssertionError(how)


SPELLINGS = ["absolute", "relative", "sub/..", "link", "inner/.."]


@pytest.mark.parametrize("how", SPELLINGS)
def test_a_lock_held_on_the_file_beside_the_description_makes_the_command_wait(notes: Notes, how: str) -> None:
    directory = _spelling(notes.root, how)
    path = os.path.join(directory, "notes.interface.json")
    crlf = notes.seed.replace(b"\n", b"\r\n")
    notes.put(crlf)
    held = _hold(notes, notes.lock)
    try:
        run = _driver(notes, "trace", "format", "--write", path)
        try:
            assert _line(run) == "waiting"
            assert notes.content() == crlf
        finally:
            held.release()
        assert _line(run) == "read"
        _out, err = _finish(run)
    finally:
        held.release()
    assert run.returncode == 0, err
    assert notes.content() == notes.seed
    # Said once, on standard error, naming the lock file as the command spells it.
    assert err == f"describe: waiting for {os.path.join(directory, LOCK)}: another process holds the lock\n"
    assert notes.beside() == ["notes.interface.json"]


def test_an_export_waits_for_a_lock_held_beside_its_description(notes: Notes) -> None:
    held = _hold(notes, notes.lock)
    try:
        run = _driver(notes, "trace", *notes.args("Notes"))
        try:
            assert _line(run) == "waiting"
            assert notes.content() == notes.seed
        finally:
            held.release()
        assert _line(run) == "read"
        _out, err = _finish(run)
    finally:
        held.release()
    assert run.returncode == 0, err
    assert notes.content() == notes.at("Notes", "2.0.0")
    assert notes.beside() == ["notes.interface.json"]


# --------------------------------------------------------------------------- #
# Nothing in the environment matters
# --------------------------------------------------------------------------- #

TMPDIRS = {
    "the same missing TMPDIR": ("missing", "missing"),
    "a missing TMPDIR and another one": ("missing", "other"),
    "two different TMPDIRs": ("one", "other"),
}


@pytest.mark.parametrize("dirs", list(TMPDIRS.values()), ids=list(TMPDIRS))
def test_a_keeper_paused_before_its_replacement_and_a_bump_exclude_each_other(notes: Notes, dirs) -> None:
    def env(name: str) -> dict[str, str]:
        where = os.path.join(notes.root, "tmp-" + name)
        if name != "missing":
            os.makedirs(where, exist_ok=True)
        return {"TMPDIR": where}

    keeper = _driver(notes, "pause-replace", *notes.args("Notes"), env=env(dirs[0]))
    try:
        assert _line(keeper) == "paused"
        bump = _driver(notes, "go", *notes.args("Notes", "--version", "3.0.0"), env=env(dirs[1]))
        try:
            assert _line(bump) == "waiting"
        finally:
            _out, keeper_err = _finish(keeper, "\n")
            _out, bump_err = _finish(bump)
    finally:
        _finish(keeper, "\n")
    assert keeper.returncode == 0 and bump.returncode == 0, (keeper_err, bump_err)
    assert notes.content() == notes.at("Notes", "3.0.0")
    assert notes.beside() == ["notes.interface.json"]
    assert not os.path.exists(os.path.join(notes.root, "tmp-missing"))


# --------------------------------------------------------------------------- #
# The lock file is removed; one a killed holder leaves is used and removed
# --------------------------------------------------------------------------- #


def test_a_process_killed_holding_the_lock_leaves_the_file_and_the_next_command_removes_it(notes: Notes) -> None:
    held = _driver(notes, "pause", *notes.args("Notes"))
    try:
        assert _line(held) == "paused"
        assert not _lock_is_free(notes.lock)
    finally:
        held.kill()
        held.communicate(timeout=WAIT)
    assert notes.beside() == [LOCK, "notes.interface.json"]
    assert os.path.getsize(notes.lock) == 0
    after = _driver(notes, "go", *notes.args("Notes", "--version", "3.0.0"))
    out, err = _finish(after)
    assert after.returncode == 0 and "waiting" not in out and err == "", (out, err)
    assert notes.content() == notes.at("Notes", "3.0.0")
    assert notes.beside() == ["notes.interface.json"]


def test_every_ending_leaves_nothing_beside_the_description(notes: Notes) -> None:
    endings = [
        (notes.args("Notes"), 0),  # a write
        (notes.args("Notes"), 0),  # nothing to write
        (notes.args("Refused"), 1),  # a refusal
        (notes.args("Notes", "--version", "1.01.0"), 2),  # a usage error inside the section
        (["format", "--write", notes.path], 0),  # nothing to write
    ]
    for argv, status in endings:
        assert describe.main(argv) == status, argv
        assert notes.beside() == ["notes.interface.json"], argv
    count = [0]

    def plain_write() -> None:
        count[0] += 1
        notes.put(notes.at("Old", f"3.0.{count[0]}"))

    notes.put(notes.seed)
    notes.monkeypatch.setattr(describe, "_after_read", plain_write)
    assert describe.main(notes.args("Notes")) == 2  # the file kept changing
    assert notes.beside() == ["notes.interface.json"]


# --------------------------------------------------------------------------- #
# Rule 2d: the file locked must still be the lock file
# --------------------------------------------------------------------------- #


def test_a_waiter_whose_lock_file_was_removed_does_not_run_beside_a_new_holder(notes: Notes) -> None:
    first = _driver(notes, "pause", *notes.args("Notes"))
    second = third = None
    try:
        assert _line(first) == "paused"
        second = _driver(notes, "taken", *notes.args("Notes", "--version", "3.0.0"))
        assert _line(second) == "waiting"
        # The first ends and removes the lock file; the second now holds the
        # removed file and is paused before it checks it.
        _finish(first, "\n")
        assert first.returncode == 0
        assert _line(second) == "taken"
        third = _driver(notes, "pause", *notes.args("Notes", "--version", "4.0.0"))
        assert _line(third) == "paused"  # inside, on a new lock file
        second.stdin.write("\n")  # type: ignore[union-attr]
        second.stdin.flush()  # type: ignore[union-attr]
        # The second finds the name leads to another file and waits for it,
        # instead of going inside beside the third.
        assert _line(second) == "waiting"
        _finish(third, "\n")
        assert third.returncode == 0
        out, err = _finish(second)
        assert second.returncode == 0, err
        assert "read" in out.split()
    finally:
        for process in (first, second, third):
            if process is not None and process.poll() is None:
                process.kill()
                process.communicate(timeout=WAIT)
    # In order: the first, the third, the second.
    assert notes.content() == notes.at("Notes", "3.0.0")
    assert notes.beside() == ["notes.interface.json"]


def test_a_crowd_on_one_file_is_inside_one_at_a_time(notes: Notes) -> None:
    log = os.path.join(notes.root, "crowd.log")
    crowd = [
        _driver(notes, "crowd", *notes.args("Notes", "--version", f"3.{n}.0"), env={"CROWD_LOG": log}) for n in range(8)
    ]
    for process in crowd:
        _out, err = _finish(process)
        assert process.returncode == 0, err
    with open(log) as handle:
        words = [line.split() for line in handle]
    assert len(words) == 16
    for at in range(0, 16, 2):
        assert words[at][0] == "in" and words[at + 1] == ["out", words[at][1]], words
    left = notes.content()
    assert left is not None and str(read(left).version) in {f"3.{n}.0" for n in range(8)}
    assert notes.beside() == ["notes.interface.json"]


# --------------------------------------------------------------------------- #
# Rule 4: without the lock, nothing is written
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("planted", ["fifo", "directory"])
def test_something_not_a_regular_file_at_the_lock_files_name(notes: Notes, planted: str) -> None:
    if planted == "fifo":
        os.mkfifo(notes.lock)
    else:
        os.mkdir(notes.lock)
    is_planted = stat.S_ISFIFO if planted == "fifo" else stat.S_ISDIR
    # Nothing to write: succeeds, as before.
    for argv in (notes.args("Old"), ["format", "--write", notes.path]):
        run = _driver(notes, "go", *argv)
        _out, err = run.communicate(timeout=WAIT)
        assert run.returncode == 0 and err == "", err
    # Something to write: fails, writing nothing.
    for argv, before in (
        (notes.args("Notes", "--version", "3.0.0"), notes.seed),
        (["format", "--write", notes.path], notes.seed.replace(b"\n", b"\r\n")),
    ):
        notes.put(before)
        run = _driver(notes, "go", *argv)
        out, err = run.communicate(timeout=WAIT)
        assert run.returncode == 2 and out == ""
        assert err == _lock_message(notes.path, "not a regular file")
        assert notes.content() == before
    assert is_planted(os.lstat(notes.lock).st_mode)
    assert sorted(os.listdir(os.path.dirname(notes.path))) == sorted([LOCK, "notes.interface.json"])


def _as_another_user() -> Callable[[], None] | None:
    """When the tests run as root (who may open any file), run the command as ``nobody``."""
    if os.geteuid() != 0:
        return None

    def drop() -> None:
        os.setgid(65534)
        os.setuid(65534)

    return drop


@dataclass
class Shared:
    """A directory any user may enter and write in, with the module and the driver, run as ``nobody`` if root."""

    root: pathlib.Path

    @property
    def path(self) -> pathlib.Path:
        return self.root / "out" / "notes.interface.json"

    def run(self, *argv: str, role: str = "go", umask: int | None = None) -> subprocess.CompletedProcess[str]:
        drop = _as_another_user()

        def before() -> None:
            if umask is not None:
                os.umask(umask)
            if drop is not None:
                drop()

        return subprocess.run(
            [sys.executable, str(self.root / "driver.py"), role, *argv],
            cwd=self.root,
            env=dict(os.environ, PYTHONDONTWRITEBYTECODE="1"),
            capture_output=True,
            text=True,
            timeout=WAIT,
            preexec_fn=before,
            check=False,
        )


@pytest.fixture
def shared() -> Iterator[Shared]:
    # pytest's own temporary directories are closed to other users.
    root = pathlib.Path(tempfile.mkdtemp(prefix="caravan-shared-"))
    try:
        os.chmod(root, 0o777)
        for parent in root.parents:
            if os.stat(parent).st_mode & 0o001 == 0:
                pytest.skip(f"{parent} cannot be entered by another user")
        (root / "notes_ro.py").write_text(MODULE)
        (root / "driver.py").write_text(DRIVER)
        setup = Shared(root)
        assert setup.run("export", "notes_ro:Old", "--version", "2.0.0").returncode == 0
        yield setup
    finally:
        shutil.rmtree(root)


def test_a_lock_file_the_process_cannot_open(shared: Shared) -> None:
    lock = shared.path.parent / LOCK
    lock.write_bytes(b"")
    os.chmod(lock, 0o000)
    if _as_another_user() is None and os.access(lock, os.R_OK):
        pytest.skip("this user can open any file")
    before = shared.path.read_bytes()
    nothing = shared.run("export", "notes_ro:Old")
    assert nothing.returncode == 0 and nothing.stdout.startswith("unchanged "), nothing.stderr
    something = shared.run("export", "notes_ro:Notes", "--version", "3.0.0")
    assert something.returncode == 2 and something.stdout == ""
    assert something.stderr == _lock_message(str(shared.path), "Permission denied")
    assert shared.path.read_bytes() == before
    assert sorted(os.listdir(shared.path.parent)) == [LOCK, "notes.interface.json"]


def test_a_directory_the_process_cannot_write(shared: Shared) -> None:
    if _as_another_user() is None:
        pytest.skip("needs root, to make a directory another user cannot write")
    os.chmod(shared.path.parent, 0o755)
    os.chown(shared.path.parent, 0, 0)
    os.chmod(shared.path, 0o666)  # the description itself may be written
    before = shared.path.read_bytes()
    nothing = shared.run("export", "notes_ro:Old")
    assert nothing.returncode == 0 and nothing.stdout.startswith("unchanged "), nothing.stderr
    something = shared.run("export", "notes_ro:Notes", "--version", "3.0.0")
    assert something.returncode == 2 and something.stdout == ""
    # The lock's message, although no temporary file could be made either.
    assert something.stderr == _lock_message(str(shared.path), "Permission denied")
    assert shared.path.read_bytes() == before
    assert sorted(os.listdir(shared.path.parent)) == ["notes.interface.json"]


READ_ONLY = {
    # case: (the file's contents (Notes: nothing new; Old: something new), the command, exit status)
    "export, something to write": ("Old", ["export", "notes_ro:Notes"], 2),
    "export --version, something to write": ("Old", ["export", "notes_ro:Notes", "--version", "3.0.0"], 2),
    "format --write, something to write": ("crlf", ["format", "--write"], 2),
    "export, nothing to write": ("Notes", ["export", "notes_ro:Notes"], 0),
    "export --version, nothing to write": ("Notes", ["export", "notes_ro:Notes", "--version", "2.0.0"], 0),
    "format --write, nothing to write": ("Notes", ["format", "--write"], 0),
    "format --write, a fault of meaning": ("unused", ["format", "--write"], 1),
}


@pytest.mark.parametrize("case", list(READ_ONLY))
def test_a_description_the_process_may_not_write_is_not_replaced(shared: Shared, case: str) -> None:
    seed, argv, status = READ_ONLY[case]
    path = shared.path
    if seed == "Notes":
        assert shared.run("export", "notes_ro:Notes", "--version", "2.0.0").returncode == 0
    elif seed == "crlf":
        path.write_bytes(path.read_bytes().replace(b"\n", b"\r\n"))
    elif seed == "unused":
        with open(COMMITTED, "rb") as committed:
            text = committed.read()
        path.write_bytes(text.replace(b'"LimitExceeded": {}', b'"LimitExceeded": {},\n    "Unused": {}'))
    if argv[0] == "format":
        argv = [*argv, str(path)]
    os.chmod(path, 0o444)
    before, listing = path.read_bytes(), sorted(os.listdir(path.parent))
    result = shared.run(*argv)
    assert result.returncode == status, result.stderr
    if status == 2:
        assert result.stdout == ""
        assert result.stderr == f"describe: cannot write {path}: Permission denied\n"
    elif status == 1:
        assert ": unused-error: " in result.stderr and "cannot write" not in result.stderr
    else:
        assert result.stderr == ""
        if argv[0] == "export":
            assert result.stdout.startswith(f"unchanged {path} Notes@2.0.0 ")
        else:
            assert result.stdout == ""
    assert path.read_bytes() == before and sorted(os.listdir(path.parent)) == listing
    assert os.stat(path).st_mode & 0o777 == 0o444


# --------------------------------------------------------------------------- #
# Rule 6: the temporary file is never broader than the description
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("mode", [0o600, 0o640])
def test_the_temporary_file_has_the_descriptions_mode_before_it_holds_bytes(notes: Notes, mode: int) -> None:
    os.chmod(notes.path, mode)
    run = _start(
        notes.root,
        os.path.join(notes.root, "driver.py"),
        "mode",
        *notes.args("Notes", "--version", "3.0.0"),
        preexec=lambda: os.umask(0o022) and None,
    )
    out, err = _finish(run)
    assert run.returncode == 0, err
    assert out.splitlines()[0] == f"mode {mode:o}"
    assert os.stat(notes.path).st_mode & 0o777 == mode
    assert notes.content() == notes.at("Notes", "3.0.0")


@pytest.mark.parametrize("umask", [0o027, 0o002])
def test_a_new_file_gets_the_default_mode_and_an_existing_one_keeps_its_own(notes: Notes, umask: int) -> None:
    new = os.path.join(notes.root, "elsewhere", "other.interface.json")
    previous = os.umask(umask)
    try:
        assert describe.main(notes.args("Elsewhere", "--version", "1.0.0")) == 0
        assert os.stat(new).st_mode & 0o7777 == 0o666 & ~umask
        os.chmod(notes.path, 0o600)
        assert describe.main(notes.args("Notes", "--version", "3.0.0")) == 0
        assert os.stat(notes.path).st_mode & 0o7777 == 0o600
    finally:
        os.umask(previous)
    assert sorted(os.listdir(os.path.dirname(new))) == ["other.interface.json"]
    assert notes.beside() == ["notes.interface.json"]


# --------------------------------------------------------------------------- #
# Two runs in two threads
# --------------------------------------------------------------------------- #


@dataclass
class Overlap:
    first: int | None
    second: int | None
    second_waited: bool
    first_paused: bool


def overlap(notes: Notes, first: list[str], second: list[str], *, during: Callable[[], None] | None = None) -> Overlap:
    """Run ``first`` until it pauses after its read, then ``second`` until it ends or waits for the lock.

    ``during`` runs in this thread while ``first`` is paused (``second`` may
    then be empty). Then ``first`` goes on.
    """
    paused, release, progressed = threading.Event(), threading.Event(), threading.Event()
    waited: list[bool] = []
    results: dict[str, int] = {}

    def hook() -> None:
        if threading.current_thread().name == "first" and not paused.is_set():
            paused.set()
            assert release.wait(WAIT)

    def busy() -> None:
        if threading.current_thread().name == "second":
            waited.append(True)
            progressed.set()

    notes.monkeypatch.setattr(describe, "_after_read", hook)
    notes.monkeypatch.setattr(describe, "_lock_busy", busy)

    reached: list[bool] = []

    def run(name: str, argv: list[str]) -> None:
        try:
            results[name] = describe.main(argv)
        finally:
            if name == "first":
                reached.append(paused.is_set())
                paused.set()
            else:
                progressed.set()

    one = threading.Thread(target=run, args=("first", first), name="first")
    one.start()
    assert paused.wait(WAIT)
    first_paused = not reached
    two = None
    if second:
        two = threading.Thread(target=run, args=("second", second), name="second")
        two.start()
        assert progressed.wait(WAIT)
    if during is not None:
        during()
    release.set()
    one.join(WAIT)
    assert not one.is_alive()
    if two is not None:
        two.join(WAIT)
        assert not two.is_alive()
    notes.monkeypatch.setattr(describe, "_after_read", None)
    notes.monkeypatch.setattr(describe, "_lock_busy", None)
    return Overlap(results.get("first"), results.get("second"), bool(waited), first_paused)


def serial(notes: Notes, *runs: list[str]) -> bytes | None:
    """What ``runs`` one after the other leave, starting from the seed; the seed is put back."""
    notes.put(notes.seed)
    for argv in runs:
        describe.main(argv)
    left = notes.content()
    notes.put(notes.seed)
    return left


def test_a_bump_made_while_an_export_keeps_the_version_survives(notes: Notes) -> None:
    kept, bump = notes.args("Notes"), notes.args("Notes", "--version", "3.0.0")
    run = overlap(notes, kept, bump)
    assert run.first_paused and (run.first, run.second) == (0, 0)
    assert notes.content() == notes.at("Notes", "3.0.0")
    assert notes.beside() == ["notes.interface.json"]


KINDS = {
    "kept": ("Notes",),
    "same": ("Notes", "--version", "2.0.0"),
    "new": ("Notes", "--version", "3.0.0"),
    "refused": ("Refused",),
}
PAIRS = [(a, b) for a in KINDS for b in KINDS]


@pytest.mark.parametrize("first, second", PAIRS, ids=[f"{a}-then-{b}" for a, b in PAIRS])
def test_every_overlapped_pair_leaves_a_serial_result(notes: Notes, first: str, second: str) -> None:
    one, two = notes.args(*KINDS[first]), notes.args(*KINDS[second])
    serials = {serial(notes, one, two), serial(notes, two, one)}
    run = overlap(notes, one, two)
    assert run.first_paused
    assert notes.content() in serials, (notes.content(), serials)
    assert run.first == (1 if first == "refused" else 0)
    assert run.second == (1 if second == "refused" else 0)
    assert notes.beside() == ["notes.interface.json"]


def test_a_second_export_waits_for_the_lock(notes: Notes) -> None:
    run = overlap(notes, notes.args("Notes"), notes.args("Notes", "--version", "3.0.0"))
    assert run.second_waited
    assert notes.content() == notes.at("Notes", "3.0.0")


def test_two_directories_do_not_wait_for_each_other(notes: Notes) -> None:
    elsewhere = os.path.join(notes.root, "elsewhere", "other.interface.json")
    run = overlap(notes, notes.args("Notes"), notes.args("Elsewhere", "--version", "1.0.0"))
    assert not run.second_waited and (run.first, run.second) == (0, 0)
    with open(elsewhere, "rb") as handle:
        assert str(read(handle.read()).identity) == "Other@1.0.0"
    assert notes.content() == notes.at("Notes", "2.0.0")
    assert sorted(os.listdir(os.path.dirname(elsewhere))) == ["other.interface.json"]


# --------------------------------------------------------------------------- #
# The second read, for a writer that takes no lock
# --------------------------------------------------------------------------- #


def test_a_plain_write_while_an_export_keeps_the_version_is_kept(notes: Notes, capsys) -> None:
    written = notes.at("Old", "3.0.0")
    run = overlap(notes, notes.args("Notes"), [], during=lambda: notes.put(written))
    assert run.first == 0
    assert notes.content() == notes.at("Notes", "3.0.0")
    assert "wrote " in capsys.readouterr().out
    assert notes.beside() == ["notes.interface.json"]


def test_an_export_that_finds_its_file_always_changed_writes_nothing(notes: Notes, capsys) -> None:
    count = [0]

    def plain_write() -> None:
        count[0] += 1
        notes.put(notes.at("Old", f"3.0.{count[0]}"))

    notes.monkeypatch.setattr(describe, "_after_read", plain_write)
    assert describe.main(notes.args("Notes")) == 2
    assert count[0] == describe._ATTEMPTS == 8  # the number the rule states
    captured = capsys.readouterr()
    assert captured.out == ""
    assert captured.err == (
        f"describe: cannot write {notes.path}: the file kept changing while it was read; nothing was written\n"
    )
    assert notes.content() == notes.at("Old", f"3.0.{count[0]}")
    assert notes.beside() == ["notes.interface.json"]


def test_a_plain_write_while_format_runs_is_kept(notes: Notes) -> None:
    notes.put(notes.at("Notes", "2.0.0").replace(b"\n", b"\r\n"))
    written = notes.at("Old", "3.0.0")
    run = overlap(notes, ["format", "--write", notes.path], [], during=lambda: notes.put(written))
    assert run.first_paused and run.first == 0
    assert notes.content() == written
    assert notes.beside() == ["notes.interface.json"]


def test_format_and_an_export_overlapped_leave_a_serial_result(notes: Notes) -> None:
    notes.seed = notes.at("Notes", "2.0.0").replace(b"\n", b"\r\n")
    formatting, bump = ["format", "--write", notes.path], notes.args("Notes", "--version", "3.0.0")
    serials = {serial(notes, formatting, bump), serial(notes, bump, formatting)}
    run = overlap(notes, formatting, bump)
    assert run.first_paused and run.first == 0
    assert notes.content() in serials
    assert notes.beside() == ["notes.interface.json"]


# --------------------------------------------------------------------------- #
# Refusals inside the section
# --------------------------------------------------------------------------- #


def _refusal_setup(notes: Notes, case: str) -> tuple[list[str], int]:
    if case == "refused form":
        return notes.args("Refused"), 1
    if case == "another interface":
        return notes.args("Other"), 1
    if case == "invalid file":
        notes.put(b"{}\n")
        return notes.args("Notes"), 1
    if case == "first export without a version":
        notes.put(None)
        return notes.args("Notes"), 2
    if case == "bad version":
        return notes.args("Notes", "--version", "1.01.0"), 2
    raise AssertionError(case)


REFUSALS = ["refused form", "another interface", "invalid file", "first export without a version", "bad version"]


@pytest.mark.parametrize("case", REFUSALS)
def test_a_refused_export_releases_the_lock_and_changes_nothing(notes: Notes, case: str, capsys) -> None:
    argv, status = _refusal_setup(notes, case)
    before, listing = notes.content(), notes.beside()
    held: list[bool] = []
    notes.monkeypatch.setattr(describe, "_after_read", lambda: held.append(not _lock_is_free(notes.lock)))
    assert describe.main(argv) == status
    assert capsys.readouterr().out == ""
    assert notes.content() == before and notes.beside() == listing
    assert all(held)
    notes.put(notes.seed)
    assert describe.main(notes.args("Notes", "--version", "3.0.0")) == 0


def test_a_directory_that_cannot_be_made_is_the_locks_failure(notes: Notes, capsys) -> None:
    os.remove(notes.path)
    os.rmdir(os.path.dirname(notes.path))
    with open(os.path.dirname(notes.path), "w") as handle:
        handle.write("a file where a directory belongs")
    assert describe.main(notes.args("Notes", "--version", "3.0.0")) == 2
    assert capsys.readouterr().err == _lock_message(notes.path, "Not a directory")
    with open(os.path.dirname(notes.path)) as handle:
        assert handle.read() == "a file where a directory belongs"


# --------------------------------------------------------------------------- #
# Two processes
# --------------------------------------------------------------------------- #


def test_two_processes_a_bump_survives(notes: Notes) -> None:
    kept = _driver(notes, "pause", *notes.args("Notes"))
    try:
        assert _line(kept) == "paused"
        bump = _driver(notes, "go", *notes.args("Notes", "--version", "3.0.0"))
        try:
            assert _line(bump) == "waiting"
        finally:
            _kept_out, kept_err = _finish(kept, "\n")
            _bump_out, bump_err = _finish(bump)
    finally:
        _finish(kept, "\n")
    assert kept.returncode == 0, kept_err
    assert bump.returncode == 0, bump_err
    assert notes.content() == notes.at("Notes", "3.0.0")
    assert notes.beside() == ["notes.interface.json"]


# --------------------------------------------------------------------------- #
# generate: the lock of the directory written to
# --------------------------------------------------------------------------- #


def _caller(snapshot: bytes, name: str = "notes.interface.json") -> tuple[str, bytes]:
    described = read(snapshot)
    return _generate.module_name(described) + ".py", _generate.generate(described, snapshot, name).encode("utf-8")


def test_generate_beside_its_input_paused_before_the_copy_and_a_bump(notes: Notes) -> None:
    out_dir = os.path.dirname(notes.path)
    generating = _driver(notes, "pause-copy", "generate", notes.path, "--out", out_dir)
    try:
        assert _line(generating) == "paused"
        bump = _driver(notes, "go", *notes.args("Notes", "--version", "3.0.0"))
        try:
            assert _line(bump) == "waiting"
        finally:
            _out, gen_err = _finish(generating, "\n")
            _out, bump_err = _finish(bump)
    finally:
        _finish(generating, "\n")
    assert generating.returncode == 0 and bump.returncode == 0, (gen_err, bump_err)
    assert notes.content() == notes.at("Notes", "3.0.0")
    module, text = _caller(notes.seed)  # the snapshot read under the lock
    with open(os.path.join(out_dir, module), "rb") as handle:
        assert handle.read() == text
    assert notes.beside() == sorted([module, "notes.interface.json"])


def test_generate_does_not_copy_a_description_over_itself(notes: Notes) -> None:
    out_dir = os.path.dirname(notes.path)
    generating = _driver(notes, "pause-copy", "generate", notes.path, "--out", out_dir)
    written = notes.at("Old", "3.0.0")
    try:
        assert _line(generating) == "paused"
        notes.put(written)  # a writer outside the lock, while generate holds its snapshot
    finally:
        _out, err = _finish(generating, "\n")
    assert generating.returncode == 0, err
    assert notes.content() == written
    module, _text = _caller(notes.seed)
    assert notes.beside() == sorted([module, "notes.interface.json"])


def test_generate_elsewhere_and_without_the_lock(notes: Notes) -> None:
    out_dir = os.path.join(notes.root, "generated")
    copy = os.path.join(out_dir, "notes.interface.json")
    module, text = _caller(notes.seed)
    assert describe.main(["generate", notes.path, "--out", out_dir]) == 0
    with open(copy, "rb") as handle:
        assert handle.read() == notes.seed
    assert sorted(os.listdir(out_dir)) == sorted([module, "notes.interface.json"])
    os.mkdir(os.path.join(out_dir, LOCK))
    # Both already hold what would be written: nothing to write, no lock needed.
    assert describe.main(["generate", notes.path, "--out", out_dir]) == 0
    os.remove(os.path.join(out_dir, module))
    run = _driver(notes, "go", "generate", notes.path, "--out", out_dir)
    out, err = run.communicate(timeout=WAIT)
    assert run.returncode == 2 and out == ""
    assert err == _lock_message(os.path.join(out_dir, module), "not a regular file")
    assert sorted(os.listdir(out_dir)) == sorted([LOCK, "notes.interface.json"])


# --------------------------------------------------------------------------- #
# The helper the cross-tool harness drives
# --------------------------------------------------------------------------- #


def _helper(notes: Notes, *argv: str) -> subprocess.Popen[str]:
    return _start(notes.root, HELPER, *argv)


def test_the_helper_exports_the_committed_description(notes: Notes) -> None:
    target = os.path.join(notes.root, "c", "conformance.interface.json")
    run = _helper(notes, "export", target, "1.2.0", "none")
    out, err = _finish(run)
    assert run.returncode == 0 and out == "done 1.2.0\n", (out, err)
    with open(target, "rb") as produced, open(COMMITTED, "rb") as committed:
        assert produced.read() == committed.read()
    refused = _helper(notes, "export", os.path.join(notes.root, "c", "absent.interface.json"), "-", "none")
    out, _err = _finish(refused)
    assert refused.returncode == 2
    assert out.startswith("refused describe: ") and "the first export needs --version" in out
    assert out.count("\n") == 1
    assert sorted(os.listdir(os.path.dirname(target))) == ["conformance.interface.json"]


def test_the_helper_paused_formatter_and_a_helper_bump(notes: Notes) -> None:
    target = os.path.join(notes.root, "c", "conformance.interface.json")
    os.makedirs(os.path.dirname(target))
    with open(COMMITTED, "rb") as committed, open(target, "wb") as handle:
        handle.write(committed.read().replace(b"\n", b"\r\n"))
    formatter = _helper(notes, "format", target, "before-replace")
    try:
        assert _line(formatter) == "paused"
        bump = _helper(notes, "export", target, "1.3.0", "none")
        try:
            assert _line(bump) == "waiting"
        finally:
            format_out, _ = _finish(formatter, "\n")
            bump_out, bump_err = _finish(bump)
    finally:
        _finish(formatter, "\n")
    assert formatter.returncode == 0 and format_out == "done 1.2.0\n"
    assert bump.returncode == 0 and bump_out == "done 1.3.0\n", bump_err
    assert bump_err.count("another process holds the lock") == 1, bump_err
    with open(target, "rb") as handle:
        assert str(read(handle.read()).version) == "1.3.0"
    assert sorted(os.listdir(os.path.dirname(target))) == ["conformance.interface.json"]


def test_the_helper_generate_paused_before_the_copy_and_a_helper_bump(notes: Notes) -> None:
    directory = os.path.join(notes.root, "c")
    target = os.path.join(directory, "conformance.interface.json")
    os.makedirs(directory)
    shutil.copyfile(COMMITTED, target)
    generating = _helper(notes, "generate", target, directory, "before-copy")
    try:
        assert _line(generating) == "paused"
        bump = _helper(notes, "export", target, "1.3.0", "none")
        try:
            assert _line(bump) == "waiting"
        finally:
            gen_out, gen_err = _finish(generating, "\n")
            bump_out, bump_err = _finish(bump)
    finally:
        _finish(generating, "\n")
    assert generating.returncode == 0 and gen_out == "done 1.2.0\n", gen_err
    assert bump.returncode == 0 and bump_out == "done 1.3.0\n", bump_err
    assert sorted(os.listdir(directory)) == ["conformance.interface.json", "conformance_caller.py"]


def test_the_helper_keeps_the_waiting_line_out_of_a_refusal(notes: Notes) -> None:
    directory = os.path.join(notes.root, "c")
    os.makedirs(directory)
    held = _hold(notes, os.path.join(directory, LOCK))
    try:
        refused = _helper(notes, "export", os.path.join(directory, "absent.interface.json"), "-", "none")
        try:
            assert _line(refused) == "waiting"
        finally:
            held.release()
        out, err = _finish(refused)
    finally:
        held.release()
    assert refused.returncode == 2
    assert out.startswith("refused describe: ") and "the first export needs --version" in out
    assert "another process" not in out and out.count("\n") == 1
    assert "describe: waiting for " in err


# --------------------------------------------------------------------------- #
# generate never puts an older description, or another interface's, in --out
# --------------------------------------------------------------------------- #

KEPT_VERSION = os.path.join(REPO, "testdata", "interface", "kept-version.txt")


def _unescape(text: str) -> bytes:
    out, at = bytearray(), 0
    simple = {"\\": b"\\", "n": b"\n", "r": b"\r", "t": b"\t"}
    while at < len(text):
        if text[at] == "\\":
            if text[at + 1] == "x":
                out.append(int(text[at + 2 : at + 4], 16))
                at += 4
                continue
            out += simple[text[at + 1]]
            at += 2
            continue
        out += text[at].encode("utf-8")
        at += 1
    return bytes(out)


def _kept_rows() -> list[tuple[str, bytes]]:
    rows = []
    with open(KEPT_VERSION, encoding="utf-8") as handle:
        for line in handle.read().split("\n"):
            if not line or line.startswith("#"):
                continue
            kept, _tab, data = line.partition("\t")
            rows.append((kept, _unescape(data)))
    return rows


def test_the_kept_version_reader_agrees_with_the_shared_table() -> None:
    rows = _kept_rows()
    assert len(rows) > 100
    for kept, data in rows:
        found = describe._kept_identity(data)
        assert (str(found[1]) if found else "-") == kept, (kept, data)


@pytest.fixture
def two_dirs(notes: Notes) -> tuple[str, str]:
    """``x/notes.interface.json`` holding the seed (``Notes@2.0.0`` from ``Old``), and the out directory."""
    source = os.path.join(notes.root, "x", "notes.interface.json")
    os.makedirs(os.path.dirname(source))
    with open(source, "wb") as handle:
        handle.write(notes.seed)
    return source, os.path.dirname(notes.path)


ADVICE = "nothing was written: remove that file or choose another --out"
COPIES = {
    "an older version": ("Notes", "1.0.0", 0, ""),
    "the same version": ("Notes", "2.0.0", 0, ""),
    "a newer version": ("Notes", "3.0.0", 2, "it holds Notes@3.0.0, newer than Notes@2.0.0; " + ADVICE),
    "another interface": ("Other", "1.0.0", 2, "it holds Other@1.0.0, another interface than Notes@2.0.0; " + ADVICE),
    "an unreadable version": (b"{", "", 2, "its version cannot be read, so Notes@2.0.0 may not replace it; " + ADVICE),
    "an unreadable name": (
        b'{"version": "1.0.0"}',
        "",
        2,
        "it holds version 1.0.0 of an interface whose name cannot be read, not Notes@2.0.0; " + ADVICE,
    ),
}


@pytest.mark.parametrize("case", list(COPIES))
def test_generate_replaces_only_the_same_interface_at_the_same_or_an_older_version(
    notes: Notes, two_dirs: tuple[str, str], case: str, capsys
) -> None:
    source, out_dir = two_dirs
    held, version, status, message = COPIES[case]
    data = held if isinstance(held, bytes) else notes.at(held, version)
    notes.put(data)
    capsys.readouterr()
    assert describe.main(["generate", source, "--out", out_dir]) == status
    captured = capsys.readouterr()
    if status == 0:
        assert notes.content() == notes.seed
        module, text = _caller(notes.seed)
        assert notes.beside() == sorted([module, "notes.interface.json"])
    else:
        assert captured.out == ""
        assert captured.err == f"describe: cannot write {notes.path}: {message}\n"
        assert notes.content() == data
        assert notes.beside() == ["notes.interface.json"]  # nothing written, the module included


def test_generate_from_an_older_description_waits_for_an_export_and_then_refuses(
    notes: Notes, two_dirs: tuple[str, str]
) -> None:
    source, out_dir = two_dirs
    export = _driver(notes, "pause-replace", *notes.args("Notes", "--version", "3.0.0"))
    try:
        assert _line(export) == "paused"
        generating = _driver(notes, "go", "generate", source, "--out", out_dir)
        try:
            assert _line(generating) == "waiting"
        finally:
            _out, export_err = _finish(export, "\n")
            gen_out, gen_err = _finish(generating)
    finally:
        _finish(export, "\n")
    assert export.returncode == 0, export_err
    assert generating.returncode == 2 and "newer than Notes@2.0.0" in gen_err, (gen_out, gen_err)
    assert notes.content() == notes.at("Notes", "3.0.0")
    assert notes.beside() == ["notes.interface.json"]


def test_generate_upgrades_a_caller_in_place(notes: Notes, two_dirs: tuple[str, str], capsys) -> None:
    source, _out = two_dirs
    out_dir = os.path.join(notes.root, "callers")
    copy = os.path.join(out_dir, "notes.interface.json")
    older = notes.at("Old", "1.0.0")
    older_dir = os.path.join(notes.root, "older")
    os.makedirs(older_dir)
    with open(os.path.join(older_dir, "notes.interface.json"), "wb") as handle:
        handle.write(older)
    assert describe.main(["generate", os.path.join(older_dir, "notes.interface.json"), "--out", out_dir]) == 0
    capsys.readouterr()
    assert describe.main(["generate", source, "--out", out_dir]) == 0
    module, text = _caller(notes.seed)
    digest = read(notes.seed).digest
    assert capsys.readouterr().out == f"wrote {os.path.join(out_dir, module)} Notes@2.0.0 {digest}\n"
    with open(copy, "rb") as handle:
        assert handle.read() == notes.seed
    with open(os.path.join(out_dir, module), "rb") as handle:
        assert handle.read() == text
    # Again: nothing to write, and it says so.
    assert describe.main(["generate", source, "--out", out_dir]) == 0
    assert capsys.readouterr().out == f"unchanged {os.path.join(out_dir, module)} Notes@2.0.0 {digest}\n"
    assert sorted(os.listdir(out_dir)) == sorted([module, "notes.interface.json"])


# --------------------------------------------------------------------------- #
# A missing directory is created only by a command about to write into it
# --------------------------------------------------------------------------- #


def test_refusals_create_no_directory(notes: Notes, capsys) -> None:
    elsewhere = os.path.join(notes.root, "elsewhere")
    assert describe.main(notes.args("Elsewhere")) == 2  # the first export needs a version
    assert not os.path.lexists(elsewhere)
    out_dir = os.path.join(notes.root, "new", "out")
    assert describe.main(["generate", os.path.join(notes.root, "absent.interface.json"), "--out", out_dir]) == 2
    assert not os.path.lexists(os.path.join(notes.root, "new"))
    assert describe.main(["format", "--write", os.path.join(notes.root, "nowhere", "x.interface.json")]) == 2
    assert not os.path.lexists(os.path.join(notes.root, "nowhere"))


def test_a_first_export_and_a_first_generate_create_the_directory(notes: Notes) -> None:
    assert describe.main(notes.args("Elsewhere", "--version", "1.0.0")) == 0
    assert sorted(os.listdir(os.path.join(notes.root, "elsewhere"))) == ["other.interface.json"]
    out_dir = os.path.join(notes.root, "new", "callers")
    assert describe.main(["generate", notes.path, "--out", out_dir]) == 0
    module, _text = _caller(notes.seed)
    assert sorted(os.listdir(out_dir)) == sorted([module, "notes.interface.json"])


def test_two_first_exports_into_one_missing_directory(notes: Notes) -> None:
    first = _driver(notes, "pause", *notes.args("Elsewhere", "--version", "1.0.0"))
    second = _driver(notes, "pause", *notes.args("Elsewhere", "--version", "2.0.0"))
    try:
        # Both have read (nothing: the directory is missing) and decided to write.
        assert _line(first) == "paused" and _line(second) == "paused"
        _out, first_err = _finish(first, "\n")
        _out, second_err = _finish(second, "\n")
    finally:
        _finish(first, "\n")
        _finish(second, "\n")
    assert first.returncode == 0 and second.returncode == 0, (first_err, second_err)
    directory = os.path.join(notes.root, "elsewhere")
    with open(os.path.join(directory, "other.interface.json"), "rb") as handle:
        left = handle.read()
    assert left in {notes.at("Elsewhere", "1.0.0"), notes.at("Elsewhere", "2.0.0")}
    assert sorted(os.listdir(directory)) == ["other.interface.json"]


# --------------------------------------------------------------------------- #
# The lock file's name is not a description's
# --------------------------------------------------------------------------- #


def test_a_path_named_like_the_lock_file_is_refused(notes: Notes, capsys) -> None:
    named = os.path.join(os.path.dirname(notes.path), LOCK)
    crlf = notes.seed.replace(b"\n", b"\r\n")
    with open(named, "wb") as handle:
        handle.write(crlf)
    message = f"describe: cannot write {named}: {LOCK} is the name of the description lock, not of a description\n"
    for argv in (["format", "--write", named], ["generate", named, "--out", os.path.join(notes.root, "g")]):
        assert describe.main(argv) == 2
        captured = capsys.readouterr()
        assert captured.out == "" and captured.err == message
        with open(named, "rb") as handle:
            assert handle.read() == crlf
    assert notes.beside() == sorted([LOCK, "notes.interface.json"])
    assert not os.path.lexists(os.path.join(notes.root, "g"))
    # format without --write only reads: it shows such a file in its exact form.
    assert describe.main(["format", named]) == 0
    assert capsys.readouterr().err == ""


# --------------------------------------------------------------------------- #
# The copy generate writes is readable by no more users than the description
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("existing", [None, 0o644], ids=["new copy", "existing 0644 copy"])
@pytest.mark.parametrize("mode", [0o600, 0o640])
def test_the_copy_is_no_broader_than_the_description(
    notes: Notes, two_dirs: tuple[str, str], mode: int, existing: int | None
) -> None:
    source, _out = two_dirs
    out_dir = os.path.join(notes.root, "y")
    os.chmod(source, mode)
    copy = os.path.join(out_dir, "notes.interface.json")
    if existing is not None:
        os.makedirs(out_dir)
        with open(copy, "wb") as handle:
            handle.write(notes.at("Old", "1.0.0"))
        os.chmod(copy, existing)
    run = _start(
        notes.root,
        os.path.join(notes.root, "driver.py"),
        "mode",
        "generate",
        source,
        "--out",
        out_dir,
        preexec=lambda: os.umask(0o022) and None,
    )
    out, err = _finish(run)
    assert run.returncode == 0, err
    want = mode if existing is None else mode & existing
    assert out.splitlines()[0] == f"mode {want:o}"  # the copy's temporary file, before its first byte
    assert os.stat(copy).st_mode & 0o777 == want
    module, _text = _caller(notes.seed)
    # The caller module is not a description: a new one gets the default mode.
    assert os.stat(os.path.join(out_dir, module)).st_mode & 0o777 == 0o644


# --------------------------------------------------------------------------- #
# A replaced description is as new as its replacement
# --------------------------------------------------------------------------- #


def test_a_replaced_description_is_not_older_than_its_rename(notes: Notes) -> None:
    run = _driver(notes, "pause-replace", *notes.args("Notes", "--version", "3.0.0"))
    try:
        assert _line(run) == "paused"
        directory = os.path.dirname(notes.path)
        (temporary,) = [name for name in os.listdir(directory) if name.endswith(".tmp")]
        written = os.stat(os.path.join(directory, temporary)).st_mtime_ns
        # Wait until the file system's clock has visibly moved past the write.
        clock = os.path.join(notes.root, "clock")
        mark = written
        while mark <= written:
            with open(clock, "ab") as handle:
                handle.write(b".")
            mark = os.stat(clock).st_mtime_ns
        _out, err = _finish(run, "\n")
    finally:
        _finish(run, "\n")
    assert run.returncode == 0, err
    assert os.stat(notes.path).st_mtime_ns >= mark
    assert notes.content() == notes.at("Notes", "3.0.0")


# --------------------------------------------------------------------------- #
# generate says what it did, in a directory it may not write
# --------------------------------------------------------------------------- #


def test_generate_in_a_read_only_out_directory_says_unchanged(shared: Shared) -> None:
    if _as_another_user() is None:
        pytest.skip("needs root, to make a directory another user cannot write")
    out_dir = shared.root / "callers"
    first = shared.run("generate", str(shared.path), "--out", str(out_dir))
    assert first.returncode == 0, first.stderr
    module = str(out_dir / "notes_caller.py")
    assert [line.split()[:2] for line in first.stdout.splitlines()] == [["wrote", module]]
    os.chown(out_dir, 0, 0)
    os.chmod(out_dir, 0o555)
    again = shared.run("generate", str(shared.path), "--out", str(out_dir))
    assert again.returncode == 0 and again.stderr == "", again.stderr
    assert [line.split()[:2] for line in again.stdout.splitlines()] == [["unchanged", module]]


# --------------------------------------------------------------------------- #
# A lock file is an empty regular file
# --------------------------------------------------------------------------- #


def _run_bounded(notes: Notes, *argv: str) -> tuple[int, str, str]:
    """Run one command in a process of its own; a hang fails the test instead of holding it."""
    run = _driver(notes, "go", *argv)
    try:
        out, err = run.communicate(timeout=20)
    finally:
        if run.poll() is None:
            run.kill()
            run.communicate(timeout=WAIT)
    return run.returncode, out, err


@pytest.mark.parametrize("command", ["format --write", "export", "generate"])
def test_a_description_reached_through_a_link_named_like_the_lock_is_not_a_lock(notes: Notes, command: str) -> None:
    directory = os.path.dirname(notes.path)
    module, _text = _caller(notes.seed)
    if command == "generate":
        assert describe.main(["generate", notes.path, "--out", directory]) == 0
    data = notes.seed
    os.remove(notes.path)
    with open(notes.lock, "wb") as handle:
        handle.write(data)
    os.symlink(LOCK, notes.path)
    listing = sorted(os.listdir(directory))
    nothing = {
        "format --write": ["format", "--write", notes.path],
        "export": notes.args("Old"),
        "generate": ["generate", notes.path, "--out", directory],
    }[command]
    status, _out, err = _run_bounded(notes, *nothing)
    assert status == 0, err
    assert os.path.islink(notes.path) and notes.content() == data
    assert sorted(os.listdir(directory)) == listing
    # Something to write: the lock cannot be taken, nothing changes.
    if command == "format --write":
        data = data.replace(b"\n", b"\r\n")
        with open(notes.lock, "wb") as handle:
            handle.write(data)
        argv, target = nothing, notes.path
    elif command == "export":
        argv, target = notes.args("Notes", "--version", "3.0.0"), notes.path
    else:
        os.remove(os.path.join(directory, module))
        argv, target = nothing, os.path.join(directory, module)
        listing = sorted(os.listdir(directory))
    status, out, err = _run_bounded(notes, *argv)
    assert status == 2 and out == ""
    assert err == _lock_message(target, "not an empty file")
    assert os.path.islink(notes.path) and notes.content() == data
    assert sorted(os.listdir(directory)) == listing


# --------------------------------------------------------------------------- #
# A writing command reads only a regular file
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("command", ["export", "format --write", "generate"])
def test_a_fifo_where_a_writing_command_reads_is_refused(notes: Notes, two_dirs: tuple[str, str], command: str) -> None:
    source, _out = two_dirs
    if command == "generate":
        out_dir = os.path.join(notes.root, "y")
        os.makedirs(out_dir)
        fifo = os.path.join(out_dir, "notes.interface.json")
        argv = ["generate", source, "--out", out_dir]
    else:
        fifo = notes.path
        os.remove(fifo)
        argv = notes.args("Notes", "--version", "3.0.0") if command == "export" else ["format", "--write", fifo]
    os.mkfifo(fifo)
    listing = sorted(os.listdir(os.path.dirname(fifo)))
    status, out, err = _run_bounded(notes, *argv)
    assert status == 2 and out == ""
    assert err == f"describe: cannot read {fifo}: not a regular file\n"
    assert stat.S_ISFIFO(os.lstat(fifo).st_mode)
    assert sorted(os.listdir(os.path.dirname(fifo))) == listing  # and no lock file left


def test_read_only_commands_still_read_a_pipe(notes: Notes) -> None:
    fifo = os.path.join(notes.root, "piped.interface.json")
    os.mkfifo(fifo)
    run = _driver(notes, "go", "format", fifo)
    with open(fifo, "wb") as handle:
        handle.write(notes.seed)
    out, err = _finish(run)
    assert run.returncode == 0 and out == notes.seed.decode(), err


# --------------------------------------------------------------------------- #
# generate decides everything, makes both files, then renames them
# --------------------------------------------------------------------------- #

# Imports the caller module named second from the directory named first, in
# a process of its own (a caller checks its description once per process),
# and builds its client: prints ``connected`` or the refusal's code.
CONNECT = """
import importlib, sys
sys.path.insert(0, sys.argv[1])
from caravan_rpc import RpcContractError
module = importlib.import_module(sys.argv[2])
try:
    module.connect(url="http://127.0.0.1:9")
except RpcContractError as error:
    print(error.code)
else:
    print("connected")
"""


def _author_env(**extra: str) -> dict[str, str]:
    """The environment of an author's process: Python's own settings for bytecode."""
    env = {name: value for name, value in os.environ.items() if name not in ("PYTHONDONTWRITEBYTECODE", "PYTHONPYCACHEPREFIX")}
    env.update(extra)
    return env


def _connects(out_dir: str, module: str = "notes_caller") -> str:
    # As an author's process runs: bytecode is written and used.
    run = subprocess.run(
        [sys.executable, "-c", CONNECT, out_dir, module],
        capture_output=True,
        text=True,
        timeout=WAIT,
        check=False,
        env=_author_env(),
    )
    assert run.returncode == 0, run.stderr
    return run.stdout.strip()


def _snapshot(directory: str) -> dict[str, tuple[bytes | None, int]]:
    """Every entry of ``directory``: its bytes (``None`` for anything but a file) and its mode bits."""
    found: dict[str, tuple[bytes | None, int]] = {}
    for name in os.listdir(directory):
        entry = os.path.join(directory, name)
        mode = os.lstat(entry).st_mode
        data = pathlib.Path(entry).read_bytes() if stat.S_ISREG(mode) else None
        found[name] = (data, stat.S_IMODE(mode))
    return found


@dataclass
class Pair:
    """A caller and its copy generated from ``older`` (``Notes@2.0.0``) into ``out``; ``newer`` is ``Notes@3.0.0``."""

    out: str
    older: str
    newer: str

    @property
    def copy(self) -> str:
        return os.path.join(self.out, "notes.interface.json")

    @property
    def module(self) -> str:
        return os.path.join(self.out, "notes_caller.py")


@pytest.fixture
def pair(notes: Notes, two_dirs: tuple[str, str]) -> Pair:
    older, _out = two_dirs
    newer = os.path.join(notes.root, "v3", "notes.interface.json")
    os.makedirs(os.path.dirname(newer))
    with open(newer, "wb") as handle:
        handle.write(notes.at("Notes", "3.0.0"))
    out_dir = os.path.join(notes.root, "callers")
    assert describe.main(["generate", older, "--out", out_dir]) == 0
    made = Pair(out_dir, older, newer)
    assert sorted(os.listdir(out_dir)) == ["notes.interface.json", "notes_caller.py"]
    assert _connects(out_dir) == "connected"
    return made


@pytest.mark.parametrize("read_only", ["the module", "the copy"])
def test_a_file_generate_may_not_write_leaves_the_pair_as_it_was(shared: Shared, read_only: str) -> None:
    older_bytes = shared.path.read_bytes()
    assert shared.run("export", "notes_ro:Notes", "--version", "3.0.0").returncode == 0
    newer_bytes = shared.path.read_bytes()
    sources: dict[str, str] = {}
    for version, data in (("v2", older_bytes), ("v3", newer_bytes)):
        source = shared.root / version / "notes.interface.json"
        source.parent.mkdir()
        source.write_bytes(data)
        os.chmod(source, 0o644)
        sources[version] = str(source)
    out_dir = shared.root / "callers"
    first = shared.run("generate", sources["v2"], "--out", str(out_dir))
    assert first.returncode == 0, first.stderr
    target = out_dir / ("notes_caller.py" if read_only == "the module" else "notes.interface.json")
    os.chmod(target, 0o444)
    before = _snapshot(str(out_dir))
    result = shared.run("generate", sources["v3"], "--out", str(out_dir))
    assert result.returncode == 2 and result.stdout == ""
    assert result.stderr == f"describe: cannot write {target}: Permission denied\n"
    assert _snapshot(str(out_dir)) == before  # bytes and modes, and nothing else there
    assert _connects(str(out_dir)) == "connected"


REFUSALS = {
    # case: (what is given to generate, exit status, the end of the message)
    "a fault of meaning": ("bad", 1, None),
    "the lock file's name": ("lock name", 2, f"{LOCK} is the name of the description lock, not of a description"),
    "a newer copy": ("older over newer", 2, "it holds Notes@3.0.0, newer than Notes@2.0.0; " + ADVICE),
    "another interface's copy": ("other", 2, "it holds Notes@2.0.0, another interface than Other@1.0.0; " + ADVICE),
    "the lock cannot be taken": ("no lock", 2, None),
}


@pytest.mark.parametrize("case", list(REFUSALS))
def test_every_refusal_of_generate_leaves_the_pair_working(notes: Notes, pair: Pair, case: str, capsys) -> None:
    given, status, message = REFUSALS[case]
    source = pair.newer
    if given == "bad":
        source = os.path.join(notes.root, "bad", "notes.interface.json")
        os.makedirs(os.path.dirname(source))
        with open(source, "wb") as handle:
            handle.write(b"{")
    elif given == "lock name":
        source = os.path.join(notes.root, "named", LOCK)
        os.makedirs(os.path.dirname(source))
        shutil.copyfile(pair.newer, source)
    elif given == "older over newer":
        assert describe.main(["generate", pair.newer, "--out", pair.out]) == 0
        source = pair.older
    elif given == "other":
        source = os.path.join(notes.root, "other", "notes.interface.json")
        os.makedirs(os.path.dirname(source))
        with open(source, "wb") as handle:
            handle.write(notes.at("Other", "1.0.0"))
    else:
        os.mkdir(os.path.join(pair.out, LOCK))
    before = _snapshot(pair.out)
    capsys.readouterr()
    assert describe.main(["generate", source, "--out", pair.out]) == status
    captured = capsys.readouterr()
    assert captured.out == ""
    if given == "bad":
        assert "cannot write" not in captured.err
    elif given == "lock name":
        assert captured.err == f"describe: cannot write {source}: {message}\n"
    elif given == "no lock":
        assert captured.err == _lock_message(pair.copy, "not a regular file")
    else:
        assert captured.err == f"describe: cannot write {pair.copy}: {message}\n"
    assert _snapshot(pair.out) == before
    assert _connects(pair.out) == "connected"


def _fail_between(*, swap: str | None = None) -> Callable[[], None]:
    """A seam that fails the second rename; with ``swap``, first puts a directory where that file was."""

    def fail() -> None:
        if swap is not None:
            os.rename(swap, swap + ".moved")
            os.makedirs(os.path.join(swap, "full"))
        raise OSError(errno.EIO, os.strerror(errno.EIO))

    return fail


@pytest.mark.parametrize("copy", ["existing", "new"])
def test_a_failed_second_rename_puts_the_first_file_back(notes: Notes, pair: Pair, copy: str, capsys) -> None:
    if copy == "new":
        os.remove(pair.copy)
    else:
        old = os.stat(pair.copy)
    before = _snapshot(pair.out)
    connected = _connects(pair.out)
    notes.monkeypatch.setattr(describe, "_between_renames", _fail_between())
    capsys.readouterr()
    assert describe.main(["generate", pair.newer, "--out", pair.out]) == 2
    captured = capsys.readouterr()
    undone = "put back" if copy == "existing" else "removed again"
    assert captured.out == ""
    assert captured.err == (
        f"describe: cannot write {pair.module}: {os.strerror(errno.EIO)}; {pair.copy} was {undone}, nothing was written\n"
    )
    assert _snapshot(pair.out) == before  # bytes and modes; no temporary file left
    if copy == "existing":
        # The same file: its inode, owner and modification time.
        now = os.stat(pair.copy)
        assert (now.st_ino, now.st_uid, now.st_gid, now.st_mtime_ns) == (old.st_ino, old.st_uid, old.st_gid, old.st_mtime_ns)
    assert _connects(pair.out) == connected
    assert connected == ("connected" if copy == "existing" else "description-invalid")


def test_without_hard_links_only_the_bytes_and_mode_are_put_back(notes: Notes, pair: Pair, capsys) -> None:
    def refused(*_args: object, **_kwargs: object) -> None:
        raise OSError(errno.EPERM, os.strerror(errno.EPERM))

    os.chmod(pair.copy, 0o640)
    old = os.stat(pair.copy)
    before = _snapshot(pair.out)
    notes.monkeypatch.setattr(os, "link", refused)
    notes.monkeypatch.setattr(describe, "_between_renames", _fail_between())
    capsys.readouterr()
    assert describe.main(["generate", pair.newer, "--out", pair.out]) == 2
    assert capsys.readouterr().err == (
        f"describe: cannot write {pair.module}: {os.strerror(errno.EIO)}; {pair.copy} was put back with its old bytes "
        "and permission bits, nothing was written\n"
    )
    assert _snapshot(pair.out) == before
    assert os.stat(pair.copy).st_ino != old.st_ino  # another file, as the message says
    assert _connects(pair.out) == "connected"


def test_a_root_owned_copy_is_put_back_by_another_user_as_it_was(shared: Shared) -> None:
    if _as_another_user() is None:
        pytest.skip("needs root, to have a copy another user does not own")
    older_bytes = shared.path.read_bytes()
    assert shared.run("export", "notes_ro:Notes", "--version", "3.0.0").returncode == 0
    newer = shared.root / "v3" / "notes.interface.json"
    newer.parent.mkdir()
    newer.write_bytes(shared.path.read_bytes())
    os.chmod(newer, 0o644)
    older = shared.root / "v2" / "notes.interface.json"
    older.parent.mkdir()
    older.write_bytes(older_bytes)
    os.chmod(older, 0o666)
    out_dir = shared.root / "callers"
    assert describe.main(["generate", str(older), "--out", str(out_dir)]) == 0  # as root
    os.chmod(out_dir, 0o777)
    for name in os.listdir(out_dir):
        os.chmod(out_dir / name, 0o666)
    copy = out_dir / "notes.interface.json"
    old = os.stat(copy)
    assert old.st_uid == 0
    before = _snapshot(str(out_dir))
    result = shared.run("generate", str(newer), "--out", str(out_dir), role="fail-between")
    assert result.returncode == 2 and result.stdout == ""
    assert result.stderr == (
        f"describe: cannot write {out_dir / 'notes_caller.py'}: {os.strerror(errno.EIO)}; {copy} was put back, "
        "nothing was written\n"
    )
    now = os.stat(copy)
    assert (now.st_ino, now.st_uid, now.st_gid, now.st_mtime_ns) == (old.st_ino, 0, old.st_gid, old.st_mtime_ns)
    assert _snapshot(str(out_dir)) == before
    assert _connects(str(out_dir)) == "connected"


def test_a_first_file_that_cannot_be_put_back_is_said(notes: Notes, pair: Pair, capsys) -> None:
    notes.monkeypatch.setattr(describe, "_between_renames", _fail_between(swap=pair.copy))
    capsys.readouterr()
    assert describe.main(["generate", pair.newer, "--out", pair.out]) == 2
    err = capsys.readouterr().err
    assert err.startswith(f"describe: cannot write {pair.module}: {os.strerror(errno.EIO)}; {pair.copy} could not be put back (")
    (kept,) = [name for name in os.listdir(pair.out) if name.endswith(".tmp")]
    assert err.endswith(
        f"); the old one is kept as {os.path.join(os.path.realpath(pair.out), kept)}, and the caller in {pair.out} "
        "refuses to connect until generate is run again\n"
    )
    assert pathlib.Path(pair.out, kept).read_bytes() == notes.seed  # the old copy
    assert sorted(os.listdir(pair.out)) == sorted(
        ["__pycache__", "notes.interface.json", "notes.interface.json.moved", "notes_caller.py", kept]
    )  # the bytecode the pair's check left


def test_a_new_copy_that_cannot_be_removed_again_is_said(notes: Notes, two_dirs: tuple[str, str], capsys) -> None:
    source, _out = two_dirs
    out_dir = os.path.join(notes.root, "y")
    os.makedirs(out_dir)
    copy = os.path.join(out_dir, "notes.interface.json")
    notes.monkeypatch.setattr(describe, "_between_renames", _fail_between(swap=copy))
    capsys.readouterr()
    assert describe.main(["generate", source, "--out", out_dir]) == 2
    err = capsys.readouterr().err
    module = os.path.join(out_dir, "notes_caller.py")
    assert err.startswith(f"describe: cannot write {module}: {os.strerror(errno.EIO)}; the new {copy} could not be removed again (")
    assert err.endswith("); nothing else was written\n")
    assert "caller" not in err.split(";", 1)[1]
    assert sorted(os.listdir(out_dir)) == ["notes.interface.json", "notes.interface.json.moved"]


@pytest.mark.parametrize("command", ["generate", "export", "format --write"])
def test_a_file_that_grows_while_it_is_read_is_read_again_and_then_refused(
    notes: Notes, two_dirs: tuple[str, str], command: str
) -> None:
    source, _out = two_dirs
    if command == "generate":
        growing = source
        argv = ["generate", source, "--out", os.path.join(notes.root, "y")]
    else:
        growing = notes.path
        argv = notes.args("Notes") if command == "export" else ["format", "--write", notes.path]
    run = _driver(notes, "grow", *argv, env={"GROW": growing})
    reads = 0
    try:
        # Each time the command has asked the file's size, this process
        # appends to it before the command reads it.
        while (line := _line(run)) == "fstat":
            reads += 1
            assert reads <= describe._ATTEMPTS
            with open(growing, "ab") as handle:
                handle.write(b" " * 16)
            assert run.stdin is not None
            run.stdin.write("\n")
            run.stdin.flush()
        out, err = _finish(run)
    finally:
        if run.poll() is None:
            run.kill()
            run.communicate(timeout=WAIT)
    assert run.returncode == 2 and line == "" and out == "", err
    assert reads == describe._ATTEMPTS
    assert err == f"describe: cannot write {growing}: the file kept changing while it was read; nothing was written\n"
    assert _lock_is_free(os.path.join(os.path.dirname(argv[-1]) if command == "generate" else os.path.dirname(notes.path), LOCK))


def test_an_interrupt_between_the_renames_puts_the_copy_back(notes: Notes, pair: Pair, capsys) -> None:
    def interrupt() -> None:
        raise KeyboardInterrupt

    old = os.stat(pair.copy)
    before = _snapshot(pair.out)
    notes.monkeypatch.setattr(describe, "_between_renames", interrupt)
    capsys.readouterr()
    with pytest.raises(KeyboardInterrupt):
        describe.main(["generate", pair.newer, "--out", pair.out])
    assert capsys.readouterr().err == (
        f"describe: {pair.module} was not written; {pair.copy} was put back, nothing was written\n"
    )
    assert _snapshot(pair.out) == before
    assert os.stat(pair.copy).st_ino == old.st_ino
    assert _connects(pair.out) == "connected"


def test_sigint_between_the_renames_puts_the_copy_back(notes: Notes, pair: Pair) -> None:
    before = _snapshot(pair.out)
    generating = _driver(notes, "pause-between", "generate", pair.newer, "--out", pair.out)
    try:
        assert _line(generating) == "paused"
        generating.send_signal(signal.SIGINT)
        _out, err = generating.communicate(timeout=WAIT)
    finally:
        if generating.poll() is None:
            generating.kill()
            generating.communicate(timeout=WAIT)
    assert generating.returncode == -signal.SIGINT, err  # how Python ends on an interrupt it does not catch
    assert f"describe: {pair.module} was not written; {pair.copy} was put back, nothing was written\n" in err
    assert _snapshot(pair.out) == before  # nothing left, the lock file included
    assert _connects(pair.out) == "connected"


@pytest.mark.parametrize("layout", ["one file name", "a file name per version"])
def test_generate_killed_between_its_renames(notes: Notes, layout: str, capsys) -> None:
    older, newer = _two_versions(notes.root, notes.seed, notes.at("Notes", "3.0.0"), layout)
    older_name, newer_name = LAYOUTS[layout]
    out_dir = os.path.join(notes.root, "callers")
    module = os.path.join(out_dir, "notes_caller.py")
    assert describe.main(["generate", older, "--out", out_dir]) == 0
    generating = _driver(notes, "pause-between", "generate", newer, "--out", out_dir)
    try:
        assert _line(generating) == "paused"
    finally:
        generating.kill()
        generating.communicate(timeout=WAIT)
    # The copy is renamed, the module is the old one.
    assert pathlib.Path(out_dir, newer_name).read_bytes() == notes.at("Notes", "3.0.0")
    assert pathlib.Path(module).read_bytes() == _caller(notes.seed, older_name)[1]
    if older_name == newer_name:
        # The new description beside the old caller: its digest no longer agrees.
        assert _connects(out_dir) == "description-mismatch"
    else:
        # The old caller's own description is still beside it.
        assert _sent(out_dir) == "Notes@2.0.0"
    capsys.readouterr()
    assert describe.main(["generate", newer, "--out", out_dir]) == 0
    assert capsys.readouterr().out.startswith(f"wrote {module} Notes@3.0.0 ")
    assert pathlib.Path(module).read_bytes() == _caller(notes.at("Notes", "3.0.0"), newer_name)[1]
    assert _sent(out_dir) == "Notes@3.0.0"


@pytest.mark.parametrize("where", ["outside --out", "inside --out"])
def test_a_fifo_given_to_generate_is_refused_at_once(notes: Notes, where: str) -> None:
    out_dir = os.path.join(notes.root, "y")
    os.makedirs(out_dir)
    if where == "inside --out":
        fifo = os.path.join(out_dir, "piped.interface.json")
    else:
        fifo = os.path.join(notes.root, "p", "piped.interface.json")
        os.makedirs(os.path.dirname(fifo))
    os.mkfifo(fifo)
    listing = sorted(os.listdir(out_dir))
    status, out, err = _run_bounded(notes, "generate", fifo, "--out", out_dir)
    assert status == 2 and out == ""
    assert err == f"describe: cannot read {fifo}: not a regular file\n"
    assert sorted(os.listdir(out_dir)) == listing  # the lock file is gone
    # Another command on --out does not wait.
    other = os.path.join(notes.root, "z", "other.interface.json")
    os.makedirs(os.path.dirname(other))
    with open(other, "wb") as handle:
        handle.write(notes.at("Other", "1.0.0"))
    status, out, err = _run_bounded(notes, "generate", other, "--out", out_dir)
    assert status == 0 and out.startswith("wrote ") and "waiting" not in err, err


def test_a_link_to_a_description_is_generated_from(notes: Notes, two_dirs: tuple[str, str]) -> None:
    source, _out = two_dirs
    os.chmod(source, 0o640)
    link = os.path.join(notes.root, "z", "notes.interface.json")
    os.makedirs(os.path.dirname(link))
    os.symlink(source, link)
    out_dir = os.path.join(notes.root, "y")
    assert describe.main(["generate", link, "--out", out_dir]) == 0
    copy = os.path.join(out_dir, "notes.interface.json")
    assert stat.S_ISREG(os.lstat(copy).st_mode) and pathlib.Path(copy).read_bytes() == notes.seed
    assert os.stat(copy).st_mode & 0o777 == 0o640
    assert _connects(out_dir) == "connected"


@pytest.mark.parametrize("change", ["replaced", "removed"])
def test_the_copy_has_the_mode_of_the_file_its_bytes_came_from(
    notes: Notes, two_dirs: tuple[str, str], change: str
) -> None:
    source, _out = two_dirs
    os.chmod(source, 0o600)
    out_dir = os.path.join(notes.root, "y")
    os.makedirs(out_dir)  # a missing one would be made, and the description read again in it
    generating = _driver(notes, "pause-copy", "generate", source, "--out", out_dir)
    try:
        assert _line(generating) == "paused"
        if change == "replaced":
            other = source + ".new"
            with open(other, "wb") as handle:
                handle.write(notes.at("Notes", "3.0.0"))
            os.chmod(other, 0o644)
            os.replace(other, source)
        else:
            os.remove(source)
        _out, err = _finish(generating, "\n")
    finally:
        _finish(generating, "\n")
    assert generating.returncode == 0, err
    copy = os.path.join(out_dir, "notes.interface.json")
    assert pathlib.Path(copy).read_bytes() == notes.seed
    assert os.stat(copy).st_mode & 0o777 == 0o600
    module, text = _caller(notes.seed)
    assert pathlib.Path(out_dir, module).read_bytes() == text


# --------------------------------------------------------------------------- #
# Two versions of one caller
# --------------------------------------------------------------------------- #

# Imports the caller module named second from the directory named first, as an
# author's process does (bytecode written and used), and calls ``add`` on the
# peer at the URL named third.
CALL = """
import importlib, sys
sys.path.insert(0, sys.argv[1])
module = importlib.import_module(sys.argv[2])
module.connect(url=sys.argv[3]).add("x")
"""


def _sent(out_dir: str, env: dict[str, str] | None = None) -> str:
    """The interface a fresh process's caller in ``out_dir`` names to its peer."""
    stub = Stub()
    stub.answer = {"ok": True, "result": 1}
    try:
        run = subprocess.run(
            [sys.executable, "-c", CALL, out_dir, "notes_caller", stub.url],
            capture_output=True,
            text=True,
            timeout=WAIT,
            check=False,
            env=env or _author_env(),
        )
        assert run.returncode == 0, run.stderr
        return str(stub.requests[-1]["headers"]["X-Caravan-Rpc-Interface"])
    finally:
        stub.close()


LAYOUTS = {
    "one file name": ("notes.interface.json", "notes.interface.json"),
    "a file name per version": ("notes-2.0.0.interface.json", "notes-3.0.0.interface.json"),
}


def _two_versions(root: str, older: bytes, newer: bytes, layout: str) -> tuple[str, str]:
    """``Notes`` at 2.0.0 and at 3.0.0, the same interface: callers of equal size."""
    paths = []
    for version, data, name in zip(("2.0.0", "3.0.0"), (older, newer), LAYOUTS[layout], strict=True):
        path = os.path.join(root, f"v{version}", name)
        os.makedirs(os.path.dirname(path))
        with open(path, "wb") as handle:
            handle.write(data)
        os.chmod(path, 0o644)
        paths.append(path)
    return paths[0], paths[1]



# --------------------------------------------------------------------------- #
# A generated caller runs from its source file, whatever bytecode was cached
# --------------------------------------------------------------------------- #
#
# ``Sample`` at 2.0.0 has the method ``gone`` and the enum ``Gone``; at 3.0.0,
# ``gone3`` and ``Gone3`` instead; at 4.0.0, neither. A fresh process with
# Python's default settings imports the caller ``sample_caller``, calls
# ``add`` on a peer that records the header, and reports what it saw.


class Kind(enum.Enum):
    A = "a"
    B = "b"


class Gone(enum.Enum):
    X = "x"


class Gone3(enum.Enum):
    Y = "y"


@dataclass
class Item:
    name: str


def _sample(version: str, pad: int = 0) -> bytes:
    """The description of ``Sample`` at ``version``; ``add``'s default ``note`` is ``pad`` characters long."""

    def add(self: object, item: Item, note: str = "p" * pad) -> int: ...

    def kind(self: object, k: Kind) -> str: ...

    def gone(self: object, g: Gone) -> str: ...

    def gone3(self: object, g: Gone3) -> str: ...

    methods: dict[str, object] = {"add": add, "kind": kind}
    if version == "2.0.0":
        methods["gone"] = gone
    elif version == "3.0.0":
        methods["gone3"] = gone3
    cls = wagon(description="sample.interface.json")(type("Sample", (), methods))
    try:
        return write(_interface.export(cls, version))
    finally:
        with _registry._lock:
            _registry._wagons.pop(cls, None)
            _registry._bump()


def _padded(version: str, name: str, size: int) -> bytes:
    """``Sample`` at ``version``, padded so that its caller, shipping the copy ``name``, is ``size`` bytes long."""
    pad = size - len(_caller(_sample(version), name)[1])
    assert pad >= 0, (version, name, size)
    data = _sample(version, pad)
    assert len(_caller(data, name)[1]) == size
    return data


def _sample_names(layout: str, older: str, newer: str) -> tuple[str, str]:
    if layout == "one file name":
        return "sample.interface.json", "sample.interface.json"
    return f"sample-{older}.interface.json", f"sample-{newer}.interface.json"


# Callers of Sample@2.0.0 as the generator wrote them before every generated
# caller began with its entry check: made by ``python -m caravan_rpc.describe
# generate`` of commit c998664 from ``_sample("2.0.0", 199)`` (a pad that
# makes each the size of its 3.0.0 caller at a pad of its own), once for each
# layout, and kept as they were written.
BEFORE_THE_ENTRY_CHECK = os.path.join(os.path.dirname(os.path.abspath(__file__)), "callers_before_the_entry_check")
BEFORE = {"one file name": "one-file-name", "a file name per version": "a-file-name-per-version"}

# Imports ``sample_caller`` from the directory named first, calls ``add`` on the
# peer at the URL named second, and prints what it saw as JSON.
SAMPLE_CALL = """
import importlib, json, os, sys
sys.path.insert(0, sys.argv[1])
if os.environ.get("SAMPLE_LOADER"):
    # A loader with a source file and no source method: it runs the bytecode
    # cached for the file (or kept at $SAMPLE_STORE), unchecked, and compiles
    # the file only without one.
    import importlib.util, marshal

    class Loader:
        def __init__(self, path):
            self.path = path

        def create_module(self, spec):
            return None

        def exec_module(self, module):
            try:
                with open(os.environ.get("SAMPLE_STORE") or importlib.util.cache_from_source(self.path), "rb") as handle:
                    code = marshal.loads(handle.read()[16:])
            except FileNotFoundError:
                with open(self.path, "rb") as handle:
                    code = compile(handle.read(), self.path, "exec")
            exec(code, module.__dict__)

    class Finder:
        def find_spec(self, name, path=None, target=None):
            if name != "sample_caller":
                return None
            file = os.path.join(sys.argv[1], "sample_caller.py")
            return importlib.util.spec_from_file_location(name, file, loader=Loader(file))

    sys.meta_path.insert(0, Finder())
try:
    module = importlib.import_module("sample_caller")
except ImportError as error:
    print(json.dumps({"import error": str(error)}))
    raise SystemExit(0)
from caravan_rpc import RpcContractError, _registry
seen = {
    "cached": getattr(module, "__cached__", None),
    "version": getattr(module, "INTERFACE_VERSION", None),
    "types": [name for name in ("Gone", "Gone3") if hasattr(module, name)],
    "classes": sum(1 for cls in _registry.wagon_classes() if cls.__name__ == "Sample"),
}
try:
    module.connect(url=sys.argv[2]).add({"name": "n"})
except RpcContractError as error:
    seen["code"], seen["message"] = error.code, error.message
print(json.dumps(seen))
"""


@dataclass
class Callers:
    """A directory any user may enter: ``out`` for the caller, ``src`` for the descriptions; a peer."""

    root: str
    stub: Stub

    @property
    def out(self) -> str:
        return os.path.join(self.root, "out")

    @property
    def module(self) -> str:
        return os.path.join(self.out, "sample_caller.py")

    def source(self, version: str, name: str, data: bytes) -> str:
        path = os.path.join(self.root, "src", version, name)
        os.makedirs(os.path.dirname(path))
        pathlib.Path(path).write_bytes(data)
        os.chmod(path, 0o644)
        return path

    def generate(self, source: str) -> None:
        assert describe.main(["generate", source, "--out", self.out]) == 0

    def call(self, *, as_another_user: bool = False, flags: tuple[str, ...] = (), **env: str) -> dict[str, object]:
        """What a fresh process saw and sent (``sent``: the identities the peer received)."""
        before = len(self.stub.requests)
        run = subprocess.run(
            [sys.executable, *flags, "-c", SAMPLE_CALL, self.out, self.stub.url],
            capture_output=True,
            text=True,
            timeout=WAIT,
            check=False,
            env=_author_env(**env),
            preexec_fn=_as_another_user() if as_another_user else None,
        )
        assert run.returncode == 0, run.stderr
        seen: dict[str, object] = json.loads(run.stdout.strip().splitlines()[-1])
        seen["sent"] = [r["headers"]["X-Caravan-Rpc-Interface"] for r in self.stub.requests[before:]]
        return seen


@pytest.fixture
def callers() -> Iterator[Callers]:
    root = tempfile.mkdtemp(prefix="caravan-callers-")
    stub = Stub()
    stub.answer = {"ok": True, "result": 1}
    try:
        os.chmod(root, 0o755)
        os.makedirs(os.path.join(root, "out"))
        os.chmod(os.path.join(root, "out"), 0o755)
        yield Callers(root, stub)
    finally:
        stub.close()
        shutil.rmtree(root)


def _another_user(callers: Callers) -> None:
    """Skip unless the caller can be run as ``nobody``."""
    if _as_another_user() is None:
        pytest.skip("needs root, to run the caller as another user")
    for parent in pathlib.Path(callers.root).parents:
        if os.stat(parent).st_mode & 0o001 == 0:
            pytest.skip(f"{parent} cannot be entered by another user")


def _pin_to_bytecode(module: str, cached: str) -> None:
    """Give ``module`` the time the timestamp bytecode ``cached`` records, and check it now has its time and size."""
    with open(cached, "rb") as handle:
        flags, seconds, size = struct.unpack("<III", handle.read(16)[4:16])
    assert flags == 0, "not bytecode that records its source's time"
    os.utime(module, (seconds, seconds))
    status = os.stat(module)
    # The precondition: by its header, the bytecode is the module's.
    assert (int(status.st_mtime) & 0xFFFFFFFF, status.st_size & 0xFFFFFFFF) == (seconds, size)


ARRANGEMENTS = [
    "ordinary",
    "the same second and size",
    "unchecked-hash bytecode",
    "checked-hash bytecode",
    "optimized unchecked-hash bytecode",
    "legacy bytecode beside the source",
    "another user's 0700 cache, run as that user",
    "readable but not removable",
    "a cache prefix set only for the caller",
    "deleted and recreated in the same second",
    "a loader with a source file and no source method",
]
# Where Python runs the bytecode of the module being replaced (the others compile the new source).
STALE = {
    "a loader with a source file and no source method",
    "the same second and size",
    "unchecked-hash bytecode",
    "optimized unchecked-hash bytecode",
    "another user's 0700 cache, run as that user",
    "readable but not removable",
    "a cache prefix set only for the caller",
    "deleted and recreated in the same second",
}


def _arrange(callers: Callers, arrangement: str, newer: str) -> tuple[dict[str, Any], dict[str, object], str]:
    """Run the caller once, arrange its bytecode, generate ``newer``; how to run it now, the first run, its cached file."""
    module = callers.module
    how: dict[str, Any] = {}
    first: dict[str, str] = {}
    if arrangement in ("another user's 0700 cache, run as that user", "readable but not removable"):
        _another_user(callers)
        how["as_another_user"] = True
    if arrangement == "a cache prefix set only for the caller":
        first["PYTHONPYCACHEPREFIX"] = how["PYTHONPYCACHEPREFIX"] = os.path.join(callers.root, "prefix")
    if arrangement == "optimized unchecked-hash bytecode":
        how["flags"] = ("-O",)
    if arrangement == "a loader with a source file and no source method":
        how["SAMPLE_LOADER"] = "1"
    seen = callers.call(**first)  # as root, when root: it writes the bytecode
    if "PYTHONPYCACHEPREFIX" in first:
        found = sorted(str(p) for p in pathlib.Path(first["PYTHONPYCACHEPREFIX"]).rglob("sample_caller.*.pyc"))
        assert len(found) == 1, found
        cached = found[0]
    else:
        cached = importlib.util.cache_from_source(module)
    assert os.path.exists(cached)
    unchecked = py_compile.PycInvalidationMode.UNCHECKED_HASH
    if arrangement == "unchecked-hash bytecode":
        py_compile.compile(module, cfile=cached, doraise=True, invalidation_mode=unchecked)
    elif arrangement == "checked-hash bytecode":
        py_compile.compile(module, cfile=cached, doraise=True, invalidation_mode=py_compile.PycInvalidationMode.CHECKED_HASH)
    elif arrangement == "optimized unchecked-hash bytecode":
        cached = importlib.util.cache_from_source(module, optimization=1)
        py_compile.compile(module, cfile=cached, doraise=True, optimize=1, invalidation_mode=unchecked)
    elif arrangement == "legacy bytecode beside the source":
        cached = module + "c"
        py_compile.compile(module, cfile=cached, doraise=True)
    elif arrangement == "another user's 0700 cache, run as that user":
        py_compile.compile(module, cfile=cached, doraise=True, invalidation_mode=unchecked)
        for path in (os.path.dirname(cached), cached):
            os.chown(path, 65534, 65534)
        os.chmod(os.path.dirname(cached), 0o700)
    elif arrangement == "deleted and recreated in the same second":
        os.remove(module)
    callers.generate(newer)
    if arrangement in (
        "the same second and size",
        "readable but not removable",
        "a cache prefix set only for the caller",
        "deleted and recreated in the same second",
    ):
        _pin_to_bytecode(module, cached)
    return how, seen, cached


def _runs_the_new_caller(seen: dict[str, object], version: str, types: list[str]) -> None:
    """The identity of ``version`` is sent, one ``Sample`` is recorded, and only ``version``'s types are there."""
    assert {name: value for name, value in seen.items() if name != "cached"} == {
        "version": version,
        "types": types,
        "classes": 1,
        "sent": [f"Sample@{version}"],
    }


COMMAND = "`python -m caravan_rpc.describe generate <file>.interface.json --out <directory>`"
SOURCE_LOADER = f"{importlib.machinery.SourceFileLoader.__module__}.{importlib.machinery.SourceFileLoader.__qualname__}"


def _refusal(name: str, state: str, step: str) -> str:
    """The refusal of the class ``Sample`` (2.0.0) of the module ``name``, not declared through the entry check."""
    return (
        f"Sample: the caller {name} (Sample@2.0.0) was not declared through the check every generated caller begins "
        f"with, so it is refused before any request is sent. {state} This is a one-time migration step: {step}, then "
        "restart the process. Until that is done, the caller is refused."
    )


def _older(source: str, files: list[str] | None = None, name: str = "sample_caller") -> str:
    if files:
        step = f"generate the caller again ({COMMAND}) and remove " + ", ".join(files)
    else:
        step = (
            f"generate the caller again ({COMMAND}), which gives the module a later modification time, so a cache "
            "that checks the source is out of date"
        )
    return _refusal(name, f"Its source file {source} is in the older format.", step)


def _current_with(source: str, files: list[str], name: str = "sample_caller") -> str:
    return _refusal(
        name,
        f"Its source file {source} is in the current format, but Python ran bytecode cached for an earlier one.",
        "remove " + ", ".join(files),
    )


def _current_without(source: str, loader: str, name: str = "sample_caller") -> str:
    who = f"the loader {loader}"
    return _refusal(
        name,
        f"Its source file {source} is in the current format, but the code that ran came from somewhere the SDK cannot "
        f"see ({who}).",
        f"clear the cache {who} keeps for {source} (generating the caller again does not help: its text is unchanged, "
        "so generate leaves the file as it is)",
    )


def _bytecode_for(cached: str) -> list[str]:
    """Every ``sample_caller.<cache tag>….pyc`` (and pytest's ``-pytest-….pyo``) beside ``cached``, as a refusal names them."""
    directory = os.path.dirname(cached)
    prefix = f"sample_caller.{sys.implementation.cache_tag}"
    return [
        os.path.join(directory, n)
        for n in sorted(os.listdir(directory))
        if n.startswith(prefix) and (n.endswith(".pyc") or (n[len(prefix) :].startswith("-pytest-") and n.endswith(".pyo")))
    ]


def _step(message: str) -> str:
    """The step a refusal prints."""
    found = re.search(r"This is a one-time migration step: (.*), then restart the process\. Until", message)
    assert found is not None, message
    return found.group(1)


@pytest.mark.parametrize("layout", ["one file name", "a file name per version"])
@pytest.mark.parametrize("arrangement", ARRANGEMENTS)
def test_a_process_started_after_generate_runs_the_new_caller(callers: Callers, layout: str, arrangement: str) -> None:
    older_name, newer_name = _sample_names(layout, "3.0.0", "4.0.0")
    size = max(len(_caller(_sample("3.0.0"), older_name)[1]), len(_caller(_sample("4.0.0"), newer_name)[1]))
    callers.generate(callers.source("3.0.0", older_name, _padded("3.0.0", older_name, size)))
    newer = callers.source("4.0.0", newer_name, _padded("4.0.0", newer_name, size))
    how, first, _cached = _arrange(callers, arrangement, newer)
    _runs_the_new_caller(first, "3.0.0", ["Gone3"])
    _runs_the_new_caller(callers.call(**how), "4.0.0", [])


@pytest.mark.parametrize("layout", ["one file name", "a file name per version"])
@pytest.mark.parametrize("arrangement", ARRANGEMENTS)
def test_bytecode_of_a_caller_written_before_the_entry_check_is_refused_until_the_step_it_names(
    callers: Callers, layout: str, arrangement: str
) -> None:
    older_name, newer_name = _sample_names(layout, "2.0.0", "3.0.0")
    before = os.path.join(BEFORE_THE_ENTRY_CHECK, BEFORE[layout])
    for name in ("sample_caller.py", older_name):
        shutil.copyfile(os.path.join(before, name), os.path.join(callers.out, name))
    newer = callers.source("3.0.0", newer_name, _padded("3.0.0", newer_name, os.path.getsize(callers.module)))
    how, first, cached = _arrange(callers, arrangement, newer)
    # The older format is refused before any request, from the first run on.
    assert (first["code"], first["sent"]) == ("description-mismatch", [])
    seen = callers.call(**how)
    if arrangement in STALE:
        files = _bytecode_for(cached)
        assert cached in files
        assert (seen["cached"], seen["code"], seen["message"], seen["sent"]) == (
            cached,
            "description-mismatch",
            _current_with(callers.module, files),
            [],
        )
        assert callers.call(**how)["sent"] == []  # until the step is taken
        step = _step(seen["message"])
        for name in step.removeprefix("remove ").split(", "):  # the step, as printed
            os.remove(name)
        seen = callers.call(**how)
    _runs_the_new_caller(seen, "3.0.0", ["Gone3"])


@pytest.mark.parametrize("bytecode", ["written", "not written"])
def test_a_caller_source_written_before_the_entry_check_is_refused_until_generated_again(
    callers: Callers, bytecode: str
) -> None:
    before = os.path.join(BEFORE_THE_ENTRY_CHECK, BEFORE["one file name"])
    for name in ("sample_caller.py", "sample.interface.json"):
        shutil.copyfile(os.path.join(before, name), os.path.join(callers.out, name))
    env = {} if bytecode == "written" else {"PYTHONDONTWRITEBYTECODE": "1"}
    files = [importlib.util.cache_from_source(callers.module)] if bytecode == "written" else None
    for _ in range(2):  # it persists
        seen = callers.call(**env)
        assert (seen["code"], seen["message"], seen["sent"]) == ("description-mismatch", _older(callers.module, files), [])
    callers.generate(callers.source("3.0.0", "sample.interface.json", _sample("3.0.0")))
    _runs_the_new_caller(callers.call(**env), "3.0.0", ["Gone3"])


# Run as ``sitecustomize`` in a process started with ``python -m sample_caller``:
# once the module has run as ``__main__``, prints what it declared and calls the peer.
AT_EXIT = """
import atexit, json, os, sys


def report():
    from caravan_rpc import RpcContractError, _registry
    main = sys.modules["__main__"]
    seen = {
        "version": getattr(main, "INTERFACE_VERSION", None),
        "types": [name for name in ("Gone", "Gone3") if hasattr(main, name)],
        "classes": sum(1 for cls in _registry.wagon_classes() if cls.__name__ == "Sample"),
    }
    try:
        main.connect(url=os.environ["SAMPLE_PEER"]).add({"name": "n"})
    except RpcContractError as error:
        seen["code"] = error.code
    print(json.dumps(seen), flush=True)


atexit.register(report)
"""


def _run_as_main(callers: Callers) -> dict[str, object]:
    site = os.path.join(callers.root, "site")
    os.makedirs(site, exist_ok=True)
    pathlib.Path(site, "sitecustomize.py").write_text(AT_EXIT)
    path = os.pathsep.join(p for p in (site, os.environ.get("PYTHONPATH")) if p)
    before = len(callers.stub.requests)
    run = subprocess.run(
        [sys.executable, "-m", "sample_caller"],
        cwd=callers.out,
        capture_output=True,
        text=True,
        timeout=WAIT,
        check=False,
        env=_author_env(PYTHONPATH=path, SAMPLE_PEER=callers.stub.url),
    )
    assert run.returncode == 0, run.stderr
    seen: dict[str, object] = json.loads(run.stdout.strip().splitlines()[-1])
    seen["sent"] = [r["headers"]["X-Caravan-Rpc-Interface"] for r in callers.stub.requests[before:]]
    return seen


@pytest.mark.parametrize("arrangement", ["the same second and size", "unchecked-hash bytecode"])
def test_a_caller_run_with_python_m_runs_its_current_declarations_once(callers: Callers, arrangement: str) -> None:
    name = "sample.interface.json"
    size = max(len(_caller(_sample("3.0.0"), name)[1]), len(_caller(_sample("4.0.0"), name)[1]))
    callers.generate(callers.source("3.0.0", name, _padded("3.0.0", name, size)))
    newer = callers.source("4.0.0", name, _padded("4.0.0", name, size))
    first = _run_as_main(callers)  # runpy writes the bytecode
    assert first == {"version": "3.0.0", "types": ["Gone3"], "classes": 1, "sent": ["Sample@3.0.0"]}
    cached = importlib.util.cache_from_source(callers.module)
    assert os.path.exists(cached)
    if arrangement == "unchecked-hash bytecode":
        py_compile.compile(callers.module, cfile=cached, doraise=True, invalidation_mode=py_compile.PycInvalidationMode.UNCHECKED_HASH)
    callers.generate(newer)
    if arrangement == "the same second and size":
        _pin_to_bytecode(callers.module, cached)
    # One Sample recorded: the declarations ran once, and they were 4.0.0's.
    assert _run_as_main(callers) == {"version": "4.0.0", "types": [], "classes": 1, "sent": ["Sample@4.0.0"]}


def test_a_caller_whose_source_cannot_be_read_is_an_import_error(callers: Callers) -> None:
    _another_user(callers)
    callers.generate(callers.source("3.0.0", "sample.interface.json", _sample("3.0.0")))
    assert callers.call()["sent"] == ["Sample@3.0.0"]  # as root: the bytecode is cached, readable by anyone
    os.chmod(callers.module, 0o600)
    assert callers.call(as_another_user=True) == {
        "import error": (
            f"cannot read the source of the generated caller sample_caller ({callers.module}): Permission denied; "
            "a generated caller is always run from its source file"
        ),
        "sent": [],
    }


def test_a_caller_shipped_as_bytecode_only_imports_and_connects(callers: Callers) -> None:
    callers.generate(callers.source("3.0.0", "sample.interface.json", _sample("3.0.0")))
    py_compile.compile(callers.module, cfile=callers.module + "c", doraise=True)
    os.remove(callers.module)
    seen = callers.call(PYTHONDONTWRITEBYTECODE="1")
    _runs_the_new_caller(seen, "3.0.0", ["Gone3"])
    assert seen["cached"] == callers.module + "c"  # what Python ran: the bytecode itself


# Imports ``sample_caller`` from the directory named first, generates it again
# from the description named third, reloads it and calls the peer named second.
RELOAD = """
import importlib, json, subprocess, sys
sys.path.insert(0, sys.argv[1])
from caravan_rpc import _registry
import sample_caller as module
generate = [sys.executable, "-m", "caravan_rpc.describe", "generate", sys.argv[3], "--out", sys.argv[1]]
subprocess.run(generate, check=True, capture_output=True)
module = importlib.reload(module)
seen = {
    "version": module.INTERFACE_VERSION,
    "types": [name for name in ("Gone", "Gone3") if hasattr(module, name)],
    "classes": sum(1 for cls in _registry.wagon_classes() if cls.__name__ == "Sample"),
}
try:
    module.connect(url=sys.argv[2]).add({"name": "n"})
except Exception as error:
    seen["error"] = f"{type(error).__name__}: {error}"
print(json.dumps(seen))
"""


def test_reloading_a_caller_after_generate_is_refused_before_any_request(callers: Callers) -> None:
    # Not supported (a process is restarted after generate): what happens now is pinned here.
    callers.generate(callers.source("3.0.0", "sample.interface.json", _sample("3.0.0")))
    newer = callers.source("4.0.0", "sample.interface.json", _sample("4.0.0"))
    run = subprocess.run(
        [sys.executable, "-c", RELOAD, callers.out, callers.stub.url, newer],
        capture_output=True,
        text=True,
        timeout=WAIT,
        check=False,
        env=_author_env(),
    )
    assert run.returncode == 0, run.stderr
    assert json.loads(run.stdout.strip().splitlines()[-1]) == {
        "version": "4.0.0",
        "types": ["Gone3"],  # the module's earlier names stay
        "classes": 2,  # the earlier Sample stays recorded beside the new one
        "error": "StartupRefusal: caravan-rpc: refused: setting-collision: Sample",
    }
    assert callers.stub.requests == []


# --------------------------------------------------------------------------- #
# A module is its namespace: every way of loading a caller runs its own file
# --------------------------------------------------------------------------- #

# Shared by the scripts below. ``seen(ns)`` is what a caller's namespace
# declares; ``call(ns)`` builds its client with only that namespace's class
# recorded (the registry refuses two classes of one name, ``setting-collision``,
# as it always has), calls ``add`` and puts every class back.
LOADING = """
import importlib, importlib.util, json, runpy, sys
from caravan_rpc import RpcContractError, _registry
from caravan_rpc._startup import StartupRefusal

URL = sys.argv[1]


def classes():
    return [cls for cls in _registry.wagon_classes() if cls.__name__ == "Sample"]


def seen(ns):
    return {
        "version": ns.get("INTERFACE_VERSION"),
        "types": [name for name in ("Gone", "Gone3") if name in ns],
        "file": ns.get("__file__"),
    }


def call(ns, alone=True):
    kept = dict(_registry._wagons)
    if alone:
        others = [cls for cls in classes() if cls is not ns["Sample"]]
        with _registry._lock:
            for cls in others:
                if cls in _registry._wagons:
                    del _registry._wagons[cls]
            _registry._bump()
    try:
        ns["connect"](url=URL).add({"name": "n"})
        return "called"
    except (RpcContractError, StartupRefusal) as error:
        return getattr(error, "code", None) or str(error)
    finally:
        with _registry._lock:
            _registry._wagons.clear()
            _registry._wagons.update(kept)
            _registry._bump()
"""

# Loads ``sample_caller`` from the directory named third (after the peer's URL
# and the way), with the caller in the directory named fourth already imported
# under that name, or nothing ("-").
LOAD = LOADING + """
way, b_dir, a_dir = sys.argv[2], sys.argv[3], sys.argv[4]
out = {}
a = None
if a_dir != "-":
    sys.path.insert(0, a_dir)
    a = importlib.import_module("sample_caller")
    out["a before"] = seen(vars(a))
    out["a called before"] = call(vars(a))
b_file = b_dir + "/sample_caller.py"
if way == "exec_module":
    spec = importlib.util.spec_from_file_location("sample_caller", b_file)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    ns = vars(module)
elif way == "run_path":
    ns = runpy.run_path(b_file)
else:
    sys.path.insert(0, b_dir)
    if way == "run_module":
        ns = runpy.run_module("sample_caller")
    elif way == "run_module, alter_sys":
        ns = runpy.run_module("sample_caller", alter_sys=True)
    else:
        ns = runpy.run_module("sample_caller", run_name="__main__", alter_sys=True)
out["loaded"] = seen(ns)
out["classes"] = len(classes())
out["loaded called"] = call(ns)
if a is not None:
    out["a is still the module"] = sys.modules["sample_caller"] is a
    out["a after"] = seen(vars(a))
    out["a called after"] = call(vars(a))
    out["both recorded"] = call(vars(a), alone=False)
print(json.dumps(out))
"""


def _two_callers(callers: Callers) -> tuple[str, str]:
    """``a``: the caller of Sample@3.0.0; ``b``: of Sample@4.0.0, under the same module name."""
    dirs = []
    for version in ("3.0.0", "4.0.0"):
        directory = os.path.join(callers.root, version)
        source = callers.source(version, "sample.interface.json", _sample(version))
        assert describe.main(["generate", source, "--out", directory]) == 0
        os.chmod(directory, 0o755)
        dirs.append(directory)
    return dirs[0], dirs[1]


def _run(callers: Callers, script: str, *argv: str) -> dict[str, Any]:
    run = subprocess.run(
        [sys.executable, "-c", script, callers.stub.url, *argv],
        capture_output=True,
        text=True,
        timeout=WAIT,
        check=False,
        env=_author_env(),
    )
    assert run.returncode == 0, run.stderr
    found: dict[str, Any] = json.loads(run.stdout.strip().splitlines()[-1])
    return found


def _sent_by(callers: Callers) -> list[str]:
    return [r["headers"]["X-Caravan-Rpc-Interface"] for r in callers.stub.requests]


WAYS = ["exec_module", "run_module", "run_module, alter_sys", "run_module as __main__", "run_path"]


@pytest.mark.parametrize("before", ["nothing imported", "another version imported under the name"])
@pytest.mark.parametrize("way", WAYS)
def test_each_way_of_loading_a_caller_runs_the_file_it_loaded(callers: Callers, way: str, before: str) -> None:
    a_dir, b_dir = _two_callers(callers)
    found = _run(callers, LOAD, way, b_dir, a_dir if before != "nothing imported" else "-")
    a = {"version": "3.0.0", "types": ["Gone3"], "file": os.path.join(a_dir, "sample_caller.py")}
    b = {"version": "4.0.0", "types": [], "file": os.path.join(b_dir, "sample_caller.py")}
    if before == "nothing imported":
        assert found == {"loaded": b, "classes": 1, "loaded called": "called"}
        assert _sent_by(callers) == ["Sample@4.0.0"]
        return
    # runpy finds a module by its name, and the name already names a's module.
    loaded = a if way.startswith("run_module") else b
    assert found == {
        "a before": a,
        "a called before": "called",
        "loaded": loaded,
        "classes": 2,  # one for each namespace
        "loaded called": "called",
        "a is still the module": True,
        "a after": a,
        "a called after": "called",
        "both recorded": "setting-collision",
    }
    assert _sent_by(callers) == ["Sample@3.0.0", f"Sample@{loaded['version']}", "Sample@3.0.0"]


# While a's declarations run (at its first class), loads b's file under the same
# name, kept out of sys.modules; then calls each.
NESTED = LOADING + """
import builtins
a_dir, b_dir = sys.argv[2], sys.argv[3]
out = {}
plain = builtins.__build_class__


def build(body, name, *args, **kwargs):
    if "b" not in out and body.__globals__.get("__file__") == a_dir + "/sample_caller.py":
        out["b"] = None
        spec = importlib.util.spec_from_file_location("sample_caller", b_dir + "/sample_caller.py")
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        out["b"] = module
    return plain(body, name, *args, **kwargs)


builtins.__build_class__ = build
sys.path.insert(0, a_dir)
import sample_caller as a
builtins.__build_class__ = plain
b = out.pop("b")
out["a"], out["b"] = seen(vars(a)), seen(vars(b))
out["classes"] = len(classes())
out["a called"], out["b called"] = call(vars(a)), call(vars(b))
print(json.dumps(out))
"""


def test_a_caller_loaded_under_the_same_name_while_another_runs_runs_its_own_file(callers: Callers) -> None:
    a_dir, b_dir = _two_callers(callers)
    assert _run(callers, NESTED, a_dir, b_dir) == {
        "a": {"version": "3.0.0", "types": ["Gone3"], "file": os.path.join(a_dir, "sample_caller.py")},
        "b": {"version": "4.0.0", "types": [], "file": os.path.join(b_dir, "sample_caller.py")},
        "classes": 2,
        "a called": "called",
        "b called": "called",
    }
    assert _sent_by(callers) == ["Sample@3.0.0", "Sample@4.0.0"]


# Imports the caller, keeps its class, imports it again after taking it out of
# sys.modules, and calls through the kept class with both recorded.
KEPT = LOADING + """
sys.path.insert(0, sys.argv[2])
import sample_caller as first
del sys.modules["sample_caller"]
import sample_caller as second
out = {"two namespaces": first is not second, "classes": len(classes())}
out["kept, both recorded"] = call(vars(first), alone=False)
out["kept, alone"] = call(vars(first))
out["new, alone"] = call(vars(second))
print(json.dumps(out))
"""


def test_a_class_kept_from_before_a_reimport(callers: Callers) -> None:
    # Each import is a namespace of its own, which entered: the kept class
    # passes the entry check, and the registry refuses the two classes of one
    # name (setting-collision) until one is taken out. What happens now is pinned.
    a_dir, _b_dir = _two_callers(callers)
    assert _run(callers, KEPT, a_dir) == {
        "two namespaces": True,
        "classes": 2,
        "kept, both recorded": "setting-collision",
        "kept, alone": "called",
        "new, alone": "called",
    }
    assert _sent_by(callers) == ["Sample@3.0.0", "Sample@3.0.0"]


# --------------------------------------------------------------------------- #
# Entered is a property of a run of the body, not of a namespace
# --------------------------------------------------------------------------- #

# Runs a new-format caller (the file named third) in a namespace, then old-format
# code (the file named fourth) in that same namespace, the way named second, and
# builds the old class's client alone: prints its code and message, how many
# bodies are running, and the SDK's keys left in the namespace.
MIXED = LOADING + """
import builtins, os, shutil
from caravan_rpc import _generated
sys.dont_write_bytecode = True
way, new_file, old_file = sys.argv[2], sys.argv[3], sys.argv[4]
out = {}
directory = os.path.dirname(new_file)


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    return spec, module


if way == "importlib.reload":
    sys.path.insert(0, directory)
    module = importlib.import_module("sample_caller")
    shutil.copyfile(old_file, new_file)
    ns = vars(importlib.reload(module))
elif way in ("exec_module twice", "exec_module twice under another name"):
    path = new_file
    if way.endswith("another name"):
        path = os.path.join(directory, "other_caller.py")
        shutil.copyfile(new_file, path)
    spec, module = load("alias" if way.endswith("another name") else "sample_caller", path)
    spec.loader.exec_module(module)
    shutil.copyfile(old_file, path)
    spec.loader.exec_module(module)
    ns = vars(module)
elif way == "a body that raised":
    spec, module = load("sample_caller", new_file)
    plain = builtins.__build_class__

    def build(body, name, *args, **kwargs):
        if body.__globals__ is vars(module):
            raise RuntimeError("stopped in the body")
        return plain(body, name, *args, **kwargs)

    builtins.__build_class__ = build
    try:
        spec.loader.exec_module(module)
    except RuntimeError as error:
        out["raised"] = str(error)
    builtins.__build_class__ = plain
    out["running after the raise"] = len(_generated._running)
    out["keys after the raise"] = sorted(k for k in vars(module) if k.startswith("__caravan"))
    shutil.copyfile(old_file, new_file)
    spec.loader.exec_module(module)
    ns = vars(module)
else:  # a copy of the namespace
    spec, module = load("sample_caller", new_file)
    spec.loader.exec_module(module)
    ns = dict(vars(module))
    with open(old_file) as handle:
        exec(compile(handle.read(), new_file, "exec"), ns)
out["version"] = ns["INTERFACE_VERSION"]
out["running"] = len(_generated._running)
out["keys"] = sorted(k for k in ns if k.startswith("__caravan"))
others = [cls for cls in classes() if cls is not ns["Sample"]]
with _registry._lock:
    for cls in others:
        _registry._wagons.pop(cls, None)
    _registry._bump()
try:
    ns["connect"](url=URL).add({"name": "n"})
    out["called"] = True
except RpcContractError as error:
    out["code"], out["message"] = error.code, error.message
print(json.dumps(out))
"""

MIXED_WAYS = ["importlib.reload", "exec_module twice", "exec_module twice under another name", "a body that raised", "a copy of the namespace"]


@pytest.mark.parametrize("way", MIXED_WAYS)
def test_old_code_run_later_in_a_namespace_a_caller_used_is_refused(callers: Callers, way: str) -> None:
    callers.generate(callers.source("3.0.0", "sample.interface.json", _sample("3.0.0")))
    old = os.path.join(BEFORE_THE_ENTRY_CHECK, BEFORE["one file name"], "sample_caller.py")
    found = _run(callers, MIXED, way, callers.module, old)
    name, source = "sample_caller", callers.module
    if way == "exec_module twice under another name":
        name, source = "alias", os.path.join(callers.out, "other_caller.py")
    expected: dict[str, Any] = {
        "version": "2.0.0",
        "running": 0,
        "keys": [],
        "code": "description-mismatch",
        # In the copy the file on disk is still the current caller: the old text
        # the test ran there came from somewhere the SDK cannot see.
        "message": _current_without(source, SOURCE_LOADER, name)
        if way == "a copy of the namespace"
        else _older(source, name=name),
    }
    if way == "a body that raised":
        expected.update({"raised": "stopped in the body", "running after the raise": 0, "keys after the raise": []})
    assert found == expected
    assert callers.stub.requests == []


# Loads the caller in the directory named third, the way named second, counting
# the classes its body builds.
ONCE = LOADING + """
import builtins
way, directory = sys.argv[2], sys.argv[3]
built = []
plain = builtins.__build_class__


def build(body, name, *args, **kwargs):
    if str(body.__globals__.get("__file__")).startswith(directory + "/"):
        built.append(name)
    return plain(body, name, *args, **kwargs)


builtins.__build_class__ = build
if way == "bytecode only":
    sys.path.insert(0, directory)
    ns = vars(importlib.import_module("sample_caller"))
else:
    ns = runpy.run_path(directory + "/sample_caller.py")
builtins.__build_class__ = plain
print(json.dumps({"built": sorted(built), "classes": len(classes()), "called": call(ns)}))
"""


@pytest.mark.parametrize("way", ["bytecode only", "run_path"])
def test_a_caller_without_source_declares_once_through_the_entry_check(callers: Callers, way: str) -> None:
    callers.generate(callers.source("3.0.0", "sample.interface.json", _sample("3.0.0")))
    if way == "bytecode only":
        py_compile.compile(callers.module, cfile=callers.module + "c", doraise=True)
        os.remove(callers.module)
    assert _run(callers, ONCE, way, callers.out) == {
        "built": ["Gone3", "Item", "Kind", "Sample"],
        "classes": 1,
        "called": "called",
    }
    assert _sent_by(callers) == ["Sample@3.0.0"]


def test_enter_without_source_is_called_by_the_modules_own_code() -> None:
    from caravan_rpc import _generated

    with pytest.raises(RuntimeError, match=r"called by the module-level code of a generated caller"):
        _generated.enter({"__name__": "elsewhere"})
    assert _generated._running == {}


# --------------------------------------------------------------------------- #
# Everything is taken from the module as loaded
# --------------------------------------------------------------------------- #

# A test pytest runs in a process of its own: it imports the caller (subject to
# pytest's assertion rewriting, by the conftest beside it), reports its loader
# and what it declared, and calls the peer.
INNER_CONFTEST = 'import pytest\n\npytest.register_assert_rewrite("sample_caller")\n'
INNER_TEST = """
import json, os, sys


def test_call():
    sys.path.insert(0, os.environ["CALLER_DIR"])
    import sample_caller as module
    from caravan_rpc import _registry
    loader = module.__spec__.loader
    seen = {
        "loader": type(loader).__name__,
        "source method": hasattr(loader, "get_source"),
        "origin": module.__spec__.origin,
        "version": module.INTERFACE_VERSION,
        "types": [name for name in ("Gone", "Gone3") if hasattr(module, name)],
        "classes": sum(1 for cls in _registry.wagon_classes() if cls.__name__ == "Sample"),
    }
    from caravan_rpc import RpcContractError
    try:
        module.connect(url=os.environ["PEER"]).add({"name": "n"})
    except RpcContractError as error:
        seen["code"], seen["message"] = error.code, error.message
    print("SEEN " + json.dumps(seen))
"""


def _pytest_dir(callers: Callers) -> str:
    inner = os.path.join(callers.root, "inner")
    os.makedirs(inner, exist_ok=True)
    pathlib.Path(inner, "conftest.py").write_text(INNER_CONFTEST)
    pathlib.Path(inner, "test_inner.py").write_text(INNER_TEST)
    return inner


def _inner_pytest(callers: Callers, inner: str, flags: tuple[str, ...] = ()) -> dict[str, Any]:
    """Run the inner test in a pytest process of its own (``flags`` go to its interpreter, ``-O`` say)."""
    before = len(callers.stub.requests)
    run = subprocess.run(
        [sys.executable, *flags, "-m", "pytest", "-q", "-s", "-p", "no:cacheprovider", "test_inner.py"],
        cwd=inner,
        capture_output=True,
        text=True,
        timeout=WAIT,
        check=False,
        env=_author_env(CALLER_DIR=callers.out, PEER=callers.stub.url),
    )
    assert run.returncode == 0, run.stdout + run.stderr
    line = next(line for line in run.stdout.splitlines() if line.startswith("SEEN "))
    seen: dict[str, Any] = json.loads(line[len("SEEN ") :])
    seen["sent"] = [r["headers"]["X-Caravan-Rpc-Interface"] for r in callers.stub.requests[before:]]
    return seen


def _pytest_cache(callers: Callers) -> list[pathlib.Path]:
    """The bytecode pytest's assertion rewriting wrote for the caller: ``.pyc``, or ``.pyo`` under ``-O``."""
    tag = sys.implementation.cache_tag
    return sorted(pathlib.Path(callers.out, "__pycache__").glob(f"sample_caller.{tag}-pytest-*.py[co]"))


@pytest.mark.parametrize("layout", ["one file name", "a file name per version"])
def test_a_caller_imported_through_pytests_assertion_rewriting_sends_the_new_identity(callers: Callers, layout: str) -> None:
    inner = _pytest_dir(callers)
    older_name, newer_name = _sample_names(layout, "3.0.0", "4.0.0")
    size = max(len(_caller(_sample("3.0.0"), older_name)[1]), len(_caller(_sample("4.0.0"), newer_name)[1]))
    callers.generate(callers.source("3.0.0", older_name, _padded("3.0.0", older_name, size)))
    newer = callers.source("4.0.0", newer_name, _padded("4.0.0", newer_name, size))
    first = _inner_pytest(callers, inner)
    # The precondition: a readable source file as the origin, and a loader with no source method.
    assert (first["loader"], first["source method"], first["origin"]) == ("AssertionRewritingHook", False, callers.module)
    assert (first["version"], first["classes"]) == ("3.0.0", 1)
    found = _pytest_cache(callers)
    assert len(found) == 1, found  # the bytecode pytest's loader wrote and checks by time and size
    os.remove(callers.module)
    callers.generate(newer)
    _pin_to_bytecode(callers.module, str(found[0]))
    seen = _inner_pytest(callers, inner)
    assert (seen["version"], seen["types"], seen["classes"]) == ("4.0.0", [], 1)
    assert _sent_by(callers) == ["Sample@3.0.0", "Sample@4.0.0"]


@pytest.mark.parametrize("cache", ["timestamp bytecode matching the old source", "unchecked-hash bytecode", "no bytecode"])
def test_an_old_source_run_by_a_cached_new_format_wrapper_is_refused(callers: Callers, cache: str) -> None:
    source = callers.source("3.0.0", "sample.interface.json", _sample("3.0.0"))
    callers.generate(source)
    old = os.path.join(BEFORE_THE_ENTRY_CHECK, BEFORE["one file name"], "sample_caller.py")
    cached = importlib.util.cache_from_source(callers.module)
    env: dict[str, str] = {}
    if cache == "no bytecode":
        env["PYTHONDONTWRITEBYTECODE"] = "1"
    else:
        assert callers.call()["sent"] == ["Sample@3.0.0"]  # the new-format bytecode is cached
        if cache == "unchecked-hash bytecode":
            py_compile.compile(callers.module, cfile=cached, doraise=True, invalidation_mode=py_compile.PycInvalidationMode.UNCHECKED_HASH)
    shutil.copyfile(old, callers.module)
    if cache == "timestamp bytecode matching the old source":
        _pin_to_bytecode(callers.module, cached)  # the cached new-format wrapper is what Python runs
    seen = callers.call(**env)
    assert (seen["code"], seen["message"], seen["sent"]) == (
        "description-mismatch",
        _older(callers.module, None if cache == "no bytecode" else [cached]),
        [],
    )
    callers.generate(source)
    _runs_the_new_caller(callers.call(**env), "3.0.0", ["Gone3"])


HAND = '''
from caravan_rpc import wagon


@wagon(description="hand.interface.json")
class Hand:
    def add(self, text: str) -> int: ...
'''


def _hand(extra: bool, version: str = "1.0.0") -> bytes:
    """The description of ``Hand`` at ``version`` (``add``, with a second parameter when ``extra``)."""

    def add(self: object, text: str) -> int: ...

    def add2(self: object, text: str, more: int = 0) -> int: ...

    cls = wagon(description="hand.interface.json")(type("Hand", (), {"add": add2 if extra else add}))
    try:
        return write(_interface.export(cls, version))
    finally:
        with _registry._lock:
            _registry._wagons.pop(cls, None)
            _registry._bump()


# Imports the module named third from the path named second (a directory or a
# zip file), builds the client of its class named fourth and calls ``add``.
RELOCATED = """
import importlib, json, sys
from caravan_rpc import RpcContractError, client
sys.path.insert(0, sys.argv[2])
module = importlib.import_module(sys.argv[3])
cls = getattr(module, sys.argv[4])
out = {"file": module.__file__}
try:
    client(cls, url=sys.argv[1]).add({"name": "n"} if sys.argv[4] == "Sample" else "x")
    out["called"] = True
except RpcContractError as error:
    out["code"], out["message"] = error.code, error.message
print(json.dumps(out))
"""


@pytest.mark.parametrize("build", ["kept, holding another version's description", "removed"])
@pytest.mark.parametrize("installed", ["matching", "mismatched"])
@pytest.mark.parametrize("package", ["a legacy .pyc", "a zip file"])
@pytest.mark.parametrize("kind", ["generated", "hand-written"])
def test_bytecode_moved_after_it_was_compiled_finds_its_description_beside_it(
    callers: Callers, kind: str, package: str, installed: str, build: str
) -> None:
    build_dir = os.path.join(callers.root, "build")
    install = os.path.join(callers.root, "install")
    os.makedirs(install)
    if kind == "generated":
        name, cls, copy = "sample_caller", "Sample", "sample.interface.json"
        good, other = _sample("3.0.0"), _sample("4.0.0")
        assert describe.main(["generate", callers.source("3.0.0", copy, good), "--out", build_dir]) == 0
        identity = "Sample@3.0.0"
    else:
        name, cls, copy = "hand", "Hand", "hand.interface.json"
        good, other = _hand(False), _hand(True)
        os.makedirs(build_dir)
        pathlib.Path(build_dir, "hand.py").write_text(HAND)
        pathlib.Path(build_dir, copy).write_bytes(good)
        identity = "Hand@1.0.0"
    module = os.path.join(build_dir, f"{name}.py")
    compiled = os.path.join(build_dir, f"{name}.pyc")
    py_compile.compile(module, cfile=compiled, doraise=True)  # the file name compiled in is the build directory's
    description = good if installed == "matching" else other
    if package == "a legacy .pyc":
        shutil.move(compiled, os.path.join(install, f"{name}.pyc"))
        pathlib.Path(install, copy).write_bytes(description)
        path = install
        loaded = os.path.join(install, f"{name}.pyc")
    else:
        path = os.path.join(install, "callers.zip")
        with zipfile.ZipFile(path, "w") as archive:
            archive.write(compiled, f"{name}.pyc")
            archive.writestr(copy, description)
        loaded = os.path.join(path, f"{name}.pyc")
    if build == "removed":
        shutil.rmtree(build_dir)
    else:
        os.remove(module)
        pathlib.Path(build_dir, copy).write_bytes(other if installed == "matching" else good)
    found = _run(callers, RELOCATED, path, name, cls)
    expected: dict[str, Any] = {"file": loaded}
    if package == "a zip file":
        # Beside the module as loaded is inside the archive, which the SDK does not open.
        expected.update(code="description-invalid", message=found.get("message"))
        assert os.path.join(path, copy) in str(found.get("message"))
    elif installed == "matching":
        expected["called"] = True
    else:
        expected.update(code="description-mismatch", message=found.get("message"))
        assert os.path.join(install, copy) in str(found.get("message"))
    assert found == expected
    assert _sent_by(callers) == ([identity] if expected.get("called") else [])


# Runs the module at the path named third (module name second) from a spec of
# the loader named fourth, without initializing the module's attributes: only
# ``__spec__`` is set, so the module has no ``__file__``; builds the client of
# its class named fifth and calls ``add``.
SPEC_ONLY = """
import importlib.machinery, importlib.util, json, sys, types
from caravan_rpc import RpcContractError, client
name, path, kind, cls_name = sys.argv[2:6]
loader_type = importlib.machinery.SourcelessFileLoader if kind == "sourceless" else importlib.machinery.SourceFileLoader
spec = importlib.util.spec_from_file_location(name, path, loader=loader_type(name, path))
module = types.ModuleType(name)
module.__spec__ = spec
out = {"no __file__": "__file__" not in vars(module), "origin": spec.origin}
exec(spec.loader.get_code(name), vars(module))
out["still no __file__"] = "__file__" not in vars(module)
try:
    client(getattr(module, cls_name), url=sys.argv[1]).add({"name": "n"} if cls_name == "Sample" else "x")
    out["called"] = True
except RpcContractError as error:
    out["code"], out["message"] = error.code, error.message
print(json.dumps(out))
"""


@pytest.mark.parametrize(
    "case",
    [
        "installed mismatched, the build directory matching",
        "installed matching, the build directory removed",
    ],
)
@pytest.mark.parametrize("loader", ["sourceless", "source"])
@pytest.mark.parametrize("kind", ["generated", "hand-written"])
def test_a_module_with_only_its_spec_origin_finds_its_description_beside_that_file(
    callers: Callers, kind: str, loader: str, case: str
) -> None:
    build_dir = os.path.join(callers.root, "build")
    install = os.path.join(callers.root, "install")
    os.makedirs(install)
    if kind == "generated":
        name, cls, copy = "sample_caller", "Sample", "sample.interface.json"
        good, other = _sample("3.0.0"), _sample("9.0.0")
        assert describe.main(["generate", callers.source("3.0.0", copy, good), "--out", build_dir]) == 0
        identity = "Sample@3.0.0"
    else:
        name, cls, copy = "hand", "Hand", "hand.interface.json"
        good, other = _hand(False), _hand(True)
        os.makedirs(build_dir)
        pathlib.Path(build_dir, "hand.py").write_text(HAND)
        pathlib.Path(build_dir, copy).write_bytes(good)
        identity = "Hand@1.0.0"
    module = os.path.join(build_dir, f"{name}.py")
    if loader == "sourceless":
        path = os.path.join(install, f"{name}.pyc")
        py_compile.compile(module, cfile=path, doraise=True)  # the build directory's path compiled in
    else:
        path = os.path.join(install, f"{name}.py")
        shutil.copyfile(module, path)
    mismatched = case.startswith("installed mismatched")
    pathlib.Path(install, copy).write_bytes(other if mismatched else good)
    if mismatched:
        pathlib.Path(build_dir, copy).write_bytes(good)
    else:
        shutil.rmtree(build_dir)
    found = _run(callers, SPEC_ONLY, name, path, loader, cls)
    # The precondition: the module has only its spec's origin, never a __file__.
    assert (found.pop("no __file__"), found.pop("still no __file__"), found.pop("origin")) == (True, True, path)
    if mismatched:
        assert found["code"] == "description-mismatch" and os.path.join(install, copy) in found["message"]
        assert _sent_by(callers) == []
    else:
        assert found == {"called": True}
        assert _sent_by(callers) == [identity]


# Runs the bytecode file named third (module name second) through a standard
# ``SourcelessFileLoader`` of that file, from a spec built the way named fourth:
# ``ModuleSpec`` and ``spec_from_loader`` give a spec without a location,
# ``spec_from_file_location`` one with it. The module never has a
# ``__file__``. Builds the client of its class named fifth and calls ``add``.
SOURCELESS = """
import json, os, sys
from importlib.machinery import ModuleSpec, SourcelessFileLoader
from importlib.util import module_from_spec, spec_from_file_location, spec_from_loader
from caravan_rpc import RpcContractError, client
name, path, built, cls_name = sys.argv[2:6]
loader = SourcelessFileLoader(name, path)
if built == "ModuleSpec":
    spec = ModuleSpec(name, loader, origin=path)
elif built == "spec_from_loader":
    spec = spec_from_loader(name, loader, origin=path)
else:
    spec = spec_from_file_location(name, path, loader=loader)
module = module_from_spec(spec)
if hasattr(module, "__file__"):
    del module.__file__
sys.modules[name] = module
loader.exec_module(module)
out = {
    "no __file__": "__file__" not in vars(module),
    "has location": spec.has_location,
    "origin": spec.origin,
    "loader's file": loader.get_filename(name),
}
try:
    client(getattr(module, cls_name), url=sys.argv[1]).add({"name": "n"} if cls_name == "Sample" else "x")
    out["called"] = True
except RpcContractError as error:
    out["code"], out["message"] = error.code, error.message
print(json.dumps(out))
"""


@pytest.mark.parametrize(
    "case",
    [
        "installed at another version, the build directory at the caller's",
        "installed at the caller's version, the build directory removed",
    ],
)
@pytest.mark.parametrize("built", ["ModuleSpec", "spec_from_loader", "spec_from_file_location"])
@pytest.mark.parametrize("kind", ["generated", "hand-written"])
def test_bytecode_run_by_a_standard_file_loader_finds_its_description_beside_that_file(
    callers: Callers, kind: str, built: str, case: str
) -> None:
    build_dir = os.path.join(callers.root, "build")
    install = os.path.join(callers.root, "install")
    os.makedirs(install)
    if kind == "generated":
        name, cls, copy = "sample_caller", "Sample", "sample.interface.json"
        good, other = _sample("1.0.0"), _sample("9.0.0")
        assert describe.main(["generate", callers.source("1.0.0", copy, good), "--out", build_dir]) == 0
    else:
        name, cls, copy = "hand", "Hand", "hand.interface.json"
        good, other = _hand(False), _hand(False, "9.0.0")  # the same shape at another version
        os.makedirs(build_dir)
        pathlib.Path(build_dir, "hand.py").write_text(HAND)
        pathlib.Path(build_dir, copy).write_bytes(good)
    path = os.path.join(install, f"{name}.pyc")
    py_compile.compile(os.path.join(build_dir, f"{name}.py"), cfile=path, doraise=True)  # the build path compiled in
    elsewhere = case.startswith("installed at another version")
    pathlib.Path(install, copy).write_bytes(other if elsewhere else good)
    if elsewhere:
        pathlib.Path(build_dir, copy).write_bytes(good)
    else:
        shutil.rmtree(build_dir)
    found = _run(callers, SOURCELESS, name, path, built, cls)
    # The precondition: no __file__; the origin, the loader's file and the installed file are one.
    assert {key: found.pop(key) for key in ("no __file__", "has location", "origin", "loader's file")} == {
        "no __file__": True,
        "has location": built == "spec_from_file_location",
        "origin": path,
        "loader's file": path,
    }
    if elsewhere and kind == "generated":
        # The generated caller is pinned to 1.0.0: the installed 9.0.0 file is refused, by its own name.
        assert found["code"] == "description-mismatch", found
        assert os.path.join(install, copy) in found["message"]
        assert _sent_by(callers) == []
    else:
        # A hand-written wagon is the version of the installed file; the generated caller its pinned one.
        assert found == {"called": True}
        assert _sent_by(callers) == [f"{cls}@9.0.0" if elsewhere else f"{cls}@1.0.0"]


def test_only_an_origin_that_names_the_file_is_the_module_file(tmp_path: pathlib.Path) -> None:
    from importlib.machinery import BuiltinImporter, FrozenImporter, ModuleSpec, SourceFileLoader, SourcelessFileLoader

    from caravan_rpc._generated import loaded_file

    file = str(tmp_path / "mod.pyc")
    other = str(tmp_path / "other.pyc")
    assert loaded_file({"__file__": file, "__spec__": ModuleSpec("mod", None, origin=other)}) == file
    assert loaded_file({"__spec__": ModuleSpec("mod", SourcelessFileLoader("mod", file), origin=file)}) == file
    assert loaded_file({"__spec__": ModuleSpec("mod", SourceFileLoader("mod", file), origin=file)}) == file
    # An origin that is not the file loader's path, or a loader that reads no file, names nothing.
    assert loaded_file({"__spec__": ModuleSpec("mod", SourcelessFileLoader("mod", other), origin=file)}) is None
    assert loaded_file({"__spec__": ModuleSpec("mod", FrozenImporter, origin="frozen")}) is None
    assert loaded_file({"__spec__": ModuleSpec("mod", BuiltinImporter, origin="built-in")}) is None
    assert loaded_file({"__spec__": ModuleSpec("mod", object(), origin=file)}) is None
    assert loaded_file({"__spec__": ModuleSpec("mod", None, origin=file)}) is None
    assert loaded_file({"__name__": "mod"}) is None


# --------------------------------------------------------------------------- #
# The printed recovery step works when followed literally
# --------------------------------------------------------------------------- #

def test_the_current_format_is_the_entry_check_as_a_statement_not_its_text() -> None:
    from caravan_rpc import _generated

    current = sorted(pathlib.Path(REPO, "conformance", "drivers", "python", "described", "callers").glob("*/conformance_caller.py"))
    assert len(current) == 3
    for path in current:
        assert _generated.is_current_format(path.read_text()), path
    old = pathlib.Path(BEFORE_THE_ENTRY_CHECK, BEFORE["one file name"], "sample_caller.py").read_text()
    assert not _generated.is_current_format(old)
    assert not _generated.is_current_format(old + "# if _caravan._generated.enter(globals()):\n")
    assert not _generated.is_current_format(old + '_TEXT = "if _caravan._generated.enter(globals()):"\n')
    assert not _generated.is_current_format(old + "if _caravan._generated.enter(__name__):\n    pass\n")
    assert not _generated.is_current_format("if (:\n")


def test_an_old_source_with_the_entry_check_in_a_comment_is_in_the_older_format(callers: Callers) -> None:
    before = os.path.join(BEFORE_THE_ENTRY_CHECK, BEFORE["one file name"])
    old = pathlib.Path(before, "sample_caller.py").read_text()
    pathlib.Path(callers.module).write_text(old + "# if _caravan._generated.enter(globals()):\n")
    shutil.copyfile(os.path.join(before, "sample.interface.json"), os.path.join(callers.out, "sample.interface.json"))
    seen = callers.call(PYTHONDONTWRITEBYTECODE="1")
    assert (seen["code"], seen["message"], seen["sent"]) == ("description-mismatch", _older(callers.module), [])


def test_an_old_source_in_a_zip_is_described_as_its_loader_gives_it(callers: Callers) -> None:
    before = os.path.join(BEFORE_THE_ENTRY_CHECK, BEFORE["one file name"])
    archive = os.path.join(callers.root, "callers.zip")
    with zipfile.ZipFile(archive, "w") as handle:
        handle.write(os.path.join(before, "sample_caller.py"), "sample_caller.py")
        handle.write(os.path.join(before, "sample.interface.json"), "sample.interface.json")
    found = _run(callers, RELOCATED, archive, "sample_caller", "Sample")
    file = os.path.join(archive, "sample_caller.py")
    assert found == {
        "file": file,
        "code": "description-mismatch",
        "message": _refusal(
            "sample_caller",
            f"Its source, as the loader zipimport.zipimporter gives it for {file}, is in the older format.",
            f"generate the caller again ({COMMAND}) and put the result where the module is loaded from, which gives "
            "the module a later modification time, so a cache that checks the source is out of date",
        ),
    }
    assert _sent_by(callers) == []


def test_the_bytecode_of_a_sibling_module_or_another_interpreter_is_not_named(callers: Callers) -> None:
    before = os.path.join(BEFORE_THE_ENTRY_CHECK, BEFORE["one file name"])
    for name in ("sample_caller.py", "sample.interface.json"):
        shutil.copyfile(os.path.join(before, name), os.path.join(callers.out, name))
    assert callers.call()["code"] == "description-mismatch"  # the old code cached
    cached = importlib.util.cache_from_source(callers.module)
    cache = os.path.dirname(cached)
    sibling = os.path.join(callers.out, "sample_caller.extra.py")
    pathlib.Path(sibling).write_text("X = 1\n")
    py_compile.compile(sibling, cfile=importlib.util.cache_from_source(sibling), doraise=True)
    other = os.path.join(cache, "sample_caller.cpython-39.pyc")
    shutil.copyfile(cached, other)
    name = "sample.interface.json"
    callers.generate(callers.source("3.0.0", name, _padded("3.0.0", name, os.path.getsize(callers.module))))
    _pin_to_bytecode(callers.module, cached)
    seen = callers.call()
    assert (seen["code"], seen["message"], seen["sent"]) == ("description-mismatch", _current_with(callers.module, [cached]), [])
    assert os.path.exists(importlib.util.cache_from_source(sibling)) and os.path.exists(other)


class Runner:
    """Runs the caller in a fresh process the way named, and follows a refusal's printed step."""

    def __init__(self, callers: Callers, way: str, env: dict[str, str], flags: tuple[str, ...] = ()) -> None:
        self.callers, self.way, self.env, self.flags = callers, way, env, flags
        self.inner = _pytest_dir(callers) if way == "pytest" else ""

    def run(self) -> dict[str, Any]:
        if self.way == "pytest":
            return _inner_pytest(self.callers, self.inner, self.flags)
        env = dict(self.env)
        if self.way != "a plain import":
            env["SAMPLE_LOADER"] = "1"
        return self.callers.call(flags=self.flags, **env)

    def follow(self, regenerate: Callable[[], None], clear: Callable[[], None]) -> tuple[list[str], dict[str, Any]]:
        """Run, and follow every printed step until the caller binds; the steps taken and the last run."""
        taken: list[str] = []
        for _ in range(3):
            seen = self.run()
            if "code" not in seen:
                return taken, seen
            assert (seen["code"], seen["sent"]) == ("description-mismatch", [])
            step = _step(seen["message"])
            if step.startswith("generate the caller again"):
                regenerate()
                if ") and remove " in step:
                    taken.append("generate and remove")
                    for name in step.split(") and remove ", 1)[1].split(", "):
                        os.remove(name)
                else:
                    taken.append("generate")
            elif step.startswith("remove "):
                taken.append("remove")
                for name in step.removeprefix("remove ").split(", "):
                    os.remove(name)
            elif step.startswith("clear the cache"):
                taken.append("clear")
                clear()
            else:
                raise AssertionError(step)
        raise AssertionError(f"still refused after {taken}")


FOLLOW = {
    # (way, state): the steps the chain takes
    ("a plain import", "older source"): ["generate and remove"],
    ("a loader with a source file and no source method", "older source"): ["generate and remove"],
    ("pytest", "older source"): ["generate and remove"],
    ("a plain import", "older source, no bytecode"): ["generate"],
    ("a plain import", "current source, timestamp bytecode"): ["remove"],
    ("a loader with a source file and no source method", "current source, timestamp bytecode"): ["remove"],
    ("pytest", "current source, pytest's bytecode only"): ["remove"],
    ("pytest", "current source, timestamp bytecode"): ["remove"],
    ("pytest", "current source, unchecked-hash bytecode"): ["remove"],
    ("a loader with a source file and no source method", "current source, bytecode kept elsewhere"): ["clear"],
}


@pytest.mark.parametrize("way, state", list(FOLLOW))
def test_following_the_printed_step_binds_the_current_caller(callers: Callers, way: str, state: str) -> None:
    before = os.path.join(BEFORE_THE_ENTRY_CHECK, BEFORE["one file name"])
    for name in ("sample_caller.py", "sample.interface.json"):
        shutil.copyfile(os.path.join(before, name), os.path.join(callers.out, name))
    name = "sample.interface.json"
    source = callers.source("3.0.0", name, _padded("3.0.0", name, os.path.getsize(callers.module)))
    cached = importlib.util.cache_from_source(callers.module)
    store = os.path.join(callers.root, "store", "sample_caller.bin")
    env: dict[str, str] = {}
    if state.endswith("kept elsewhere"):
        env = {"PYTHONDONTWRITEBYTECODE": "1", "SAMPLE_STORE": store}
        os.makedirs(os.path.dirname(store))
        py_compile.compile(callers.module, cfile=store, doraise=True)  # the old code, where no cache is looked for
    if state.endswith("no bytecode"):
        env = {"PYTHONDONTWRITEBYTECODE": "1"}
    runner = Runner(callers, way, env)
    if state not in ("current source, pytest's bytecode only", "older source, no bytecode") and not state.endswith("kept elsewhere"):
        assert callers.call()["code"] == "description-mismatch"  # a plain import caches the old code
    if state.endswith("unchecked-hash bytecode"):
        py_compile.compile(callers.module, cfile=cached, doraise=True, invalidation_mode=py_compile.PycInvalidationMode.UNCHECKED_HASH)
    if way == "pytest":
        assert runner.run()["code"] == "description-mismatch"  # pytest caches the old code its own way
    if state.startswith("current source"):
        callers.generate(source)  # the current caller in its place, at the same size
        if way == "pytest":
            pins = _pytest_cache(callers)
            assert len(pins) == 1, pins
            _pin_to_bytecode(callers.module, str(pins[0]))  # pytest's cache stays valid
        elif not state.endswith("kept elsewhere"):
            _pin_to_bytecode(callers.module, cached)

    def clear() -> None:
        os.remove(store)

    taken, seen = runner.follow(lambda: callers.generate(source), clear)
    assert len(taken) == 1 and taken == FOLLOW[(way, state)]  # every chain is one step
    assert (seen["version"], seen["classes"], seen["sent"]) == ("3.0.0", 1, ["Sample@3.0.0"])


@pytest.mark.parametrize("ordinary", [False, True], ids=["pytest's cache alone", "an ordinary cache beside it"])
@pytest.mark.parametrize("optimized", [False, True], ids=["python -m pytest", "python -O -m pytest"])
def test_following_the_printed_step_under_pytest_with_or_without_optimization_binds_the_current_caller(
    callers: Callers, optimized: bool, ordinary: bool
) -> None:
    before = os.path.join(BEFORE_THE_ENTRY_CHECK, BEFORE["one file name"])
    for name in ("sample_caller.py", "sample.interface.json"):
        shutil.copyfile(os.path.join(before, name), os.path.join(callers.out, name))
    runner = Runner(callers, "pytest", {}, ("-O",) if optimized else ())
    assert runner.run()["code"] == "description-mismatch"  # pytest's loader caches the old code its own way
    rewritten = _pytest_cache(callers)
    # The precondition: pytest's own cache name, which under -O ends .pyo.
    assert [path.suffix for path in rewritten] == [".pyo" if optimized else ".pyc"], rewritten
    name = "sample.interface.json"
    callers.generate(callers.source("3.0.0", name, _padded("3.0.0", name, os.path.getsize(callers.module))))
    _pin_to_bytecode(callers.module, str(rewritten[0]))  # pytest's cache stays valid for the current source
    expected = {str(rewritten[0])}
    if ordinary:
        expected.add(py_compile.compile(callers.module, optimize=int(optimized), doraise=True))
    stale = runner.run()
    assert (stale["version"], stale["code"], stale["sent"]) == ("2.0.0", "description-mismatch", [])
    step = _step(stale["message"])
    assert step.startswith("remove "), step
    named = step.removeprefix("remove ").split(", ")
    assert set(named) == expected, step  # the module's own cache files, nothing else
    for path in named:
        os.remove(path)
    fresh = runner.run()
    assert "code" not in fresh, fresh
    assert (fresh["version"], fresh["classes"], fresh["sent"]) == ("3.0.0", 1, ["Sample@3.0.0"])


# --------------------------------------------------------------------------- #
# A generate that does not complete leaves every entry as it was
# --------------------------------------------------------------------------- #


def _entries(directory: str) -> dict[str, tuple[int, bytes | str | None, int, int, int]]:
    """Every entry of ``directory`` as itself: its kind, its target or bytes, mode bits, owner and inode."""
    found: dict[str, tuple[int, bytes | str | None, int, int, int]] = {}
    for name in os.listdir(directory):
        entry = os.path.join(directory, name)
        status = os.lstat(entry)
        content: bytes | str | None = None
        if stat.S_ISLNK(status.st_mode):
            content = os.readlink(entry)
        elif stat.S_ISREG(status.st_mode):
            content = pathlib.Path(entry).read_bytes()
        found[name] = (stat.S_IFMT(status.st_mode), content, stat.S_IMODE(status.st_mode), status.st_uid, status.st_ino)
    return found


LINKS = {
    # case: (where the link leads, relative to the directory or absolute, and what is there)
    "a link to nothing": ("missing.interface.json", None),
    "a link to a file beside it": ("older.interface.json", "beside"),
    "a link to a file in another directory": ("elsewhere", "elsewhere"),
}


@pytest.mark.parametrize("fallback", [False, True], ids=["kept by a hard link", "kept by a new symbolic link"])
@pytest.mark.parametrize("case", list(LINKS))
def test_a_failed_generate_leaves_a_symbolic_link_at_the_copy_as_it_was(
    notes: Notes, pair: Pair, case: str, fallback: bool, capsys
) -> None:
    target, where = LINKS[case]
    older = notes.at("Old", "1.0.0")
    if where == "beside":
        pathlib.Path(pair.out, target).write_bytes(older)
    elif where == "elsewhere":
        target = os.path.join(notes.root, "elsewhere", "notes.interface.json")
        os.makedirs(os.path.dirname(target))
        pathlib.Path(target).write_bytes(older)
    os.remove(pair.copy)
    os.symlink(target, pair.copy)
    before = _entries(pair.out)
    if fallback:

        def refused(*_args: object, **_kwargs: object) -> None:
            raise OSError(errno.EPERM, os.strerror(errno.EPERM))

        notes.monkeypatch.setattr(os, "link", refused)
    notes.monkeypatch.setattr(describe, "_between_renames", _fail_between())
    capsys.readouterr()
    assert describe.main(["generate", pair.newer, "--out", pair.out]) == 2
    put = "put back as a new symbolic link to the same target" if fallback else "put back"
    assert capsys.readouterr().err == (
        f"describe: cannot write {pair.module}: {os.strerror(errno.EIO)}; {pair.copy} was {put}, nothing was written\n"
    )
    assert os.readlink(pair.copy) == target
    after = _entries(pair.out)
    if fallback:  # a new link: all but its inode
        assert {name: entry[:4] for name, entry in after.items()} == {name: entry[:4] for name, entry in before.items()}
    else:
        assert after == before


def test_a_completed_generate_replaces_a_symbolic_link_by_a_file(notes: Notes, pair: Pair) -> None:
    os.remove(pair.copy)
    os.symlink("missing.interface.json", pair.copy)
    assert describe.main(["generate", pair.newer, "--out", pair.out]) == 0
    assert not os.path.islink(pair.copy)
    assert pathlib.Path(pair.copy).read_bytes() == notes.at("Notes", "3.0.0")


def _sticky_callers(shared: Shared) -> tuple[str, str, str]:
    """A sticky directory root owns, a caller generated there by root from 2.0.0, and the 3.0.0 description."""
    older_bytes = shared.path.read_bytes()
    assert shared.run("export", "notes_ro:Old", "--version", "3.0.0").returncode == 0
    older, newer = _two_versions(str(shared.root), older_bytes, shared.path.read_bytes(), "one file name")
    out_dir = str(shared.root / "callers")
    os.makedirs(out_dir)
    os.chmod(out_dir, 0o1777)
    return out_dir, older, newer


@pytest.mark.parametrize("copy_is", ["a link to nothing", "a regular file"])
def test_a_module_another_user_owns_in_a_sticky_directory_is_refused_before_anything_is_renamed(
    shared: Shared, copy_is: str
) -> None:
    if _as_another_user() is None:
        pytest.skip("needs root, to own files another user may not rename over")
    out_dir, older, newer = _sticky_callers(shared)
    assert describe.main(["generate", older, "--out", out_dir]) == 0  # as root: root owns both
    copy, module = os.path.join(out_dir, "notes.interface.json"), os.path.join(out_dir, "notes_caller.py")
    os.chmod(module, 0o666)  # it may be written, not renamed over
    if copy_is == "a link to nothing":
        os.remove(copy)
        os.symlink("missing.interface.json", copy)
    os.lchown(copy, 65534, 65534)  # the copy is the other user's own
    before = _entries(out_dir)
    result = shared.run("generate", newer, "--out", out_dir)
    assert result.returncode == 2 and result.stdout == ""
    assert result.stderr == (
        f"describe: cannot write {module}: it belongs to another user in a directory where only its owner may "
        "replace it (the sticky bit); nothing was written\n"
    )
    assert _entries(out_dir) == before  # the copy's inode too: nothing renamed, nothing left
    if copy_is == "a link to nothing":
        assert os.readlink(copy) == "missing.interface.json"


def test_a_link_another_user_owns_at_the_modules_name_in_a_sticky_directory_is_refused(shared: Shared) -> None:
    if _as_another_user() is None:
        pytest.skip("needs root, to own a link another user may not rename over")
    out_dir, older, _newer = _sticky_callers(shared)
    module = os.path.join(out_dir, "notes_caller.py")
    os.symlink("missing_caller.py", module)  # root's
    before = _entries(out_dir)
    result = shared.run("generate", older, "--out", out_dir)
    assert result.returncode == 2 and result.stdout == ""
    assert result.stderr.startswith(f"describe: cannot write {module}: it belongs to another user")
    assert _entries(out_dir) == before
    assert os.readlink(module) == "missing_caller.py"


def test_the_sticky_check_reads_cap_fowner_from_the_process_status() -> None:
    assert describe._fowner_in("Name:\tpython\nCapEff:\t0000000000000008\n") is True
    assert describe._fowner_in("CapEff:\t00000000a80425fb\n") is True  # a container's default set
    assert describe._fowner_in("CapEff:\t0000000000000007\n") is False
    assert describe._fowner_in("CapEff:\tnot hex\n") is None
    assert describe._fowner_in("Name:\tpython\n") is None


def _with_fowner_as_nobody(*argv: str) -> list[str]:
    keep = ["--inh-caps=+fowner", "--ambient-caps=+fowner"]
    return ["setpriv", "--reuid=65534", "--regid=65534", "--clear-groups", *keep, *argv]


def test_a_user_with_cap_fowner_may_replace_another_users_module_in_a_sticky_directory(shared: Shared) -> None:
    if _as_another_user() is None or shutil.which("setpriv") is None:
        pytest.skip("needs root and setpriv, to run as another user who keeps CAP_FOWNER")
    status = subprocess.run(
        _with_fowner_as_nobody(sys.executable, "-c", "print(open('/proc/self/status').read())"),
        capture_output=True,
        text=True,
        timeout=WAIT,
        check=False,
    )
    if status.returncode != 0 or not describe._fowner_in(status.stdout):
        pytest.skip(f"setpriv could not keep CAP_FOWNER for another user: {status.stderr.strip()}")
    out_dir, older, newer = _sticky_callers(shared)
    assert describe.main(["generate", older, "--out", out_dir]) == 0  # as root: root owns both
    module = os.path.join(out_dir, "notes_caller.py")
    os.chmod(module, 0o666)
    os.lchown(os.path.join(out_dir, "notes.interface.json"), 65534, 65534)
    result = subprocess.run(
        _with_fowner_as_nobody(sys.executable, str(shared.root / "driver.py"), "go", "generate", newer, "--out", out_dir),
        cwd=shared.root,
        env=dict(os.environ, PYTHONDONTWRITEBYTECODE="1"),
        capture_output=True,
        text=True,
        timeout=WAIT,
        check=False,
    )
    assert result.returncode == 0 and result.stdout.startswith(f"wrote {module} Notes@3.0.0 "), result.stderr
    assert os.lstat(module).st_uid == 65534
