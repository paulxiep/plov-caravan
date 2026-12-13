"""How a generated caller module is run: always from its source file.

A caller written by ``python -m caravan_rpc.describe generate`` begins::

    import caravan_rpc as _caravan

    if _caravan._generated.enter(globals()):
        ...every declaration...

Everything about a caller is taken from the module as loaded: its namespace
and the file that namespace names; nothing from a module name, a loader's
interface, an outer wrapper, or a path recorded when the code was compiled.
:func:`enter` works only from the dictionary it is given, never from
``sys.modules``, so a module loaded under any name, any number of times, by
any loader (an import, ``exec_module`` of a module kept out of
``sys.modules``, ``runpy``, ``python -m``) runs its own source in its own
namespace.

Whatever code Python loaded for the module (bytecode of any age or kind,
wherever it was cached, or the source freshly compiled), its first statement
after the SDK's import calls :func:`enter` with its namespace, and ``enter``
runs the module's body itself, then returns ``False``: the code Python loaded
runs only up to that call. The body is the source file the namespace names
(``__file__``, else ``__spec__.origin`` where that names the file:
:func:`loaded_file`) when that is an existing source file:
``enter`` reads it and decodes it as Python does, and compiles it under that
file name, so the declarations are those of the file on disk at that moment,
whatever the loader offers. Only where there is no such file is the loader
asked for source (an archive). Where neither gives source (a deployment that
ships bytecode only, a frozen program), the body is the module code that
called.

A class is checked only if the code that declares it vouches for itself:
during a run, the body's own ``enter(globals())`` call is reached (it
returns ``True`` and the declarations under it run, once). ``@wagon`` records
on a generated caller's class whether it was declared after that point of a
run of its namespace (:func:`entry_of`). Nothing is stored in the namespace.
The SDK builds a client only for such a class: code an older generator wrote
has no entry statement, so its classes are refused before they send anything,
whatever ran it (a cached wrapper in the new format included), and so is old
code run later in a namespace an earlier run used.
"""

from __future__ import annotations

import ast
import importlib.machinery
import importlib.util
import os
import sys
import threading
from dataclasses import dataclass
from types import CodeType
from typing import Any

# The namespaces (by identity) whose body enter() is running, and whether the
# body's own entry statement has been reached in that run.
_running: dict[int, bool] = {}
_lock = threading.Lock()


def enter(namespace: dict[str, Any]) -> bool:
    """Run the body of the module whose namespace this is; ``True`` when the caller is that body, being run."""
    with _lock:
        if id(namespace) in _running:
            _running[id(namespace)] = True
            return True
    spec = namespace.get("__spec__")
    label = getattr(spec, "name", None) or namespace.get("__name__")
    file = loaded_file(namespace)
    origin = file if file is not None else str(label)
    found = source_of(file, getattr(spec, "loader", None), getattr(spec, "name", None))
    if found.where == "unreadable":
        raise ImportError(
            f"cannot read the source of the generated caller {label} ({origin}): {found.reason}; "
            "a generated caller is always run from its source file",
            name=label,
            path=origin,
        ) from found.error
    if found.text is not None:
        code = compile(found.text, origin, "exec", dont_inherit=True)
    else:
        # No source: the body is the module code that called.
        caller = sys._getframe(1)
        try:
            if caller.f_globals is not namespace or caller.f_code.co_name != "<module>":
                raise RuntimeError(
                    "caravan_rpc._generated.enter(globals()) is called by the module-level code of a generated "
                    "caller, with that module's own namespace"
                )
            code = caller.f_code
        finally:
            del caller
    _run(code, namespace)
    return False


def _run(code: CodeType, namespace: dict[str, Any]) -> None:
    with _lock:
        _running[id(namespace)] = False
    try:
        exec(code, namespace)
    finally:
        with _lock:
            _running.pop(id(namespace), None)


def loaded_file(namespace: dict[str, Any]) -> str | None:
    """The file a module is, as loaded: its ``__file__``, else its spec's origin when that names the file.

    A spec's origin names the file when the spec has a location, or when its
    loader is the standard source or bytecode file loader of that same path
    (a spec built from such a loader without ``spec_from_file_location``
    says it has no location, yet the loader reads that file). Any other
    origin (``frozen``, ``built-in``, a loader's own label) names no file.

    Every question about a caller's file is answered here: the source the
    entry check runs, the name it compiles under, the directory of a
    ``description=`` marker, the file a refusal names.
    """
    file = namespace.get("__file__")
    if isinstance(file, str):
        return file
    spec = namespace.get("__spec__")
    origin = getattr(spec, "origin", None)
    if not isinstance(origin, str):
        return None
    if getattr(spec, "has_location", False):
        return origin
    loader = getattr(spec, "loader", None)
    if isinstance(loader, _FILE_LOADERS) and _loader_path(loader) == origin:
        return origin
    return None


# The standard loaders that read the one file they were made for, at their ``path``.
_FILE_LOADERS = (importlib.machinery.SourceFileLoader, importlib.machinery.SourcelessFileLoader)


def _loader_path(loader: Any) -> str | None:
    try:
        return os.fspath(loader.path)
    except (AttributeError, TypeError):
        return None


def loaded_cached(namespace: dict[str, Any]) -> str | None:
    """The cached file of a module, as loaded: its ``__cached__``, else its spec's ``cached``."""
    cached = namespace.get("__cached__")
    if isinstance(cached, str):
        return cached
    cached = getattr(namespace.get("__spec__"), "cached", None)
    return cached if isinstance(cached, str) else None


@dataclass(frozen=True)
class Source:
    """A module's source: its text, and where it came from ("file", "loader"), or why there is none."""

    text: str | None
    where: str  # "file", "loader", "none" or "unreadable"
    reason: str | None = None
    error: BaseException | None = None


def source_of(file: str | None, loader: Any, name: str | None) -> Source:
    """The source of a module, the one way the entry check and a refusal both find it.

    The file the module is, as loaded, when that is a source file that
    exists; else what its loader's ``get_source`` gives (an archive); else
    none. A file or loader that fails to give it is "unreadable", with the
    reason.
    """
    if file is not None and _is_source_file(file):
        try:
            return Source(_read_source(file), "file")
        except OSError as exc:
            return Source(None, "unreadable", exc.strerror or str(exc), exc)
    get_source = getattr(loader, "get_source", None)
    if get_source is not None and name is not None:
        try:
            text = get_source(name)
        except (ImportError, OSError) as exc:
            cause = exc.__cause__ if isinstance(exc, ImportError) and exc.__cause__ is not None else exc
            return Source(None, "unreadable", getattr(cause, "strerror", None) or str(cause), exc)
        if isinstance(text, str):
            return Source(text, "loader")
    return Source(None, "none")


def _is_source_file(file: str) -> bool:
    return os.path.splitext(file)[1] in importlib.machinery.SOURCE_SUFFIXES and os.path.isfile(file)


def _read_source(file: str) -> str:
    """The text of a source file, decoded as Python decodes it (byte-order mark, coding line, line endings)."""
    with open(file, "rb") as handle:
        return importlib.util.decode_source(handle.read())


def is_current_format(source: str) -> bool:
    """Whether ``source`` is a generated caller in the current format.

    It is when its module level holds an ``if`` whose test is exactly the
    entry check, ``_caravan._generated.enter(globals())``: the source is
    parsed, never run, so a comment or a string that spells the call does not
    count.
    """
    try:
        tree = ast.parse(source)
    except (SyntaxError, ValueError):
        return False
    for node in tree.body:
        if not isinstance(node, ast.If):
            continue
        test = node.test
        if (
            isinstance(test, ast.Call)
            and not test.keywords
            and len(test.args) == 1
            and isinstance(test.func, ast.Attribute)
            and test.func.attr == "enter"
            and isinstance(test.func.value, ast.Attribute)
            and test.func.value.attr == "_generated"
            and isinstance(test.func.value.value, ast.Name)
            and test.func.value.value.id == "_caravan"
            and isinstance(test.args[0], ast.Call)
            and isinstance(test.args[0].func, ast.Name)
            and test.args[0].func.id == "globals"
            and not test.args[0].args
            and not test.args[0].keywords
        ):
            return True
    return False


@dataclass(frozen=True)
class Entry:
    """Of a class: whether its body reached its entry statement in a run, and its module's facts as loaded."""

    entered: bool
    source: str | None  # the file the module is, as loaded
    cached: str | None  # its cached file, as loaded
    loader: Any  # its spec's loader, asked for source where the file is not a source file
    name: str | None  # its spec's name, for that loader

    @property
    def loader_name(self) -> str | None:
        """The loader's type, qualified."""
        kind = type(self.loader)
        return None if self.loader is None else f"{kind.__module__}.{kind.__qualname__}"


def entry_of(namespace: dict[str, Any]) -> Entry:
    """The :class:`Entry` of a class being declared now in ``namespace``."""
    with _lock:
        entered = _running.get(id(namespace)) is True
    spec = namespace.get("__spec__")
    return Entry(entered, loaded_file(namespace), loaded_cached(namespace), getattr(spec, "loader", None), getattr(spec, "name", None))


@dataclass(frozen=True)
class Found:
    """What the SDK finds, when it refuses a class, of the module that declared it."""

    state: str  # "older", "current", "absent" or "unreadable"
    where: str  # where the source came from: "file", "loader", or "none"
    reason: str | None  # why the source cannot be read
    bytecode: tuple[str, ...]  # every bytecode file this interpreter would load for the module, by full path


def find(entry: Entry) -> Found:
    """Find the source as the entry check does, and look in the cache directory, now."""
    bytecode = tuple(_bytecode_files(entry))
    try:
        source = source_of(entry.source, entry.loader, entry.name)
    except (SyntaxError, UnicodeDecodeError):
        # Not text Python reads: not a caller in the current format.
        return Found("older", "file", None, bytecode)
    if source.where == "unreadable":
        return Found("unreadable", "none", source.reason, bytecode)
    if source.text is None:
        return Found("absent", "none", None, bytecode)
    return Found("current" if is_current_format(source.text) else "older", source.where, None, bytecode)


def _bytecode_files(entry: Entry) -> list[str]:
    """What this interpreter would load for the module from its cache directory, and the cached file itself.

    ``<stem>.<cache tag>`` (this interpreter's tag, read when asked), then
    either the interpreter's own naming, ``.…`` ending ``.pyc`` (``.pyc``,
    ``.opt-1.pyc``), or the naming of pytest's assertion rewriting,
    ``-pytest-…`` ending ``.pyc``, or ``.pyo`` when pytest runs under ``-O``.
    A file of another module whose name begins with this one's
    (``<stem>.extra.…``), of another interpreter, or named any other way, is
    not named.
    """
    cached = entry.cached
    if cached is None and entry.source is not None and os.path.splitext(entry.source)[1] in importlib.machinery.SOURCE_SUFFIXES:
        try:
            cached = importlib.util.cache_from_source(entry.source)
        except (NotImplementedError, ValueError):
            cached = None
    if cached is None or entry.source is None:
        return []
    directory = os.path.dirname(cached)
    stem = os.path.splitext(os.path.basename(entry.source))[0]
    try:
        names = sorted(os.listdir(directory))
    except OSError:
        names = []
    tag = sys.implementation.cache_tag
    prefix = f"{stem}.{tag}"
    found = [] if tag is None else [os.path.join(directory, n) for n in names if _is_cache_name(n, prefix)]
    if os.path.isfile(cached) and cached not in found:
        found.append(cached)
    return [name for name in found if os.path.isfile(name)]


def _is_cache_name(name: str, prefix: str) -> bool:
    """Whether ``name`` is ``prefix`` (``<stem>.<cache tag>``) followed by the interpreter's or pytest's cache naming."""
    if not name.startswith(prefix):
        return False
    rest = name[len(prefix) :]
    if rest.startswith("."):
        return rest.endswith(".pyc")
    return rest.startswith("-pytest-") and rest.endswith((".pyc", ".pyo"))
