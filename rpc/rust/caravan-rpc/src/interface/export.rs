//! Writing a description from a described trait's Rust declarations:
//! `caravan_rpc::export::<dyn Trait>(version)`, run from an example built with
//! `CARAVAN_EXPORT=1`. It writes the file the trait's
//! `#[wagon(description = "…")]` names and never checks that file against the
//! code: the ordinary build does that.
//!
//! A first export needs a version. A later one keeps the version of the file
//! that is there, unless one is given. Only the `version` member of an
//! existing file is read, by the rule of `interface/kept.rs` (one leading
//! byte-order mark skipped), and the file need not be a valid description
//! otherwise. The build of a described wagon reads a faulty file's version by
//! the same rule, and offers the export with no version only when it keeps
//! one.
//!
//! An export writes nothing the ordinary build would refuse for the
//! description alone: the description meets the format's rules
//! ([`Description::validate`]) and the build's depth limit
//! ([`depth`](super::depth)) before the writer gives it its bytes. A refused
//! export leaves the file there as it was, and no temporary file.
//!
//! Exports to one destination that run at once leave the file one of them
//! would leave if they ran one after the other. From before the first read
//! of the file to the replacement of the file, an export holds an exclusive
//! lock on `.caravan-description.lock` in the destination's directory
//! ([`lock_file`]), which the system releases if the process ends. The lock
//! is the one the Python SDK's commands and the conformance kit's formatter
//! take, by the rule stated in `conformance/describe/README.md`. An export
//! that cannot take it writes nothing: it succeeds when the file already
//! holds its bytes, and otherwise fails ([`ExportError::LockUnavailable`]).
//! An export given no version also reads the file again just before
//! replacing it, and starts over when the file is no longer the one its
//! version was read from, for a writer that does not take the lock.
//!
//! The macros emit, for a described wagon, an implementation of [`Described`]
//! for `dyn Trait`, and for each struct, enum and error enum with a derive,
//! an implementation of [`Describe`] or [`DescribeErrors`]. They call a
//! [`Collector`], which builds the [`Description`](super::model::Description)
//! from them: a named type is queued the first time it is reached and its
//! fields are described later from a worklist, so a recursive type ends and
//! nothing recurses over the types' nesting except a type's own list, map and
//! `Option` levels.

use std::any::TypeId;
use std::collections::{BTreeMap, VecDeque};
use std::path::{Path, PathBuf};

use serde_json::Value;

use super::model::{
    DeclaredError, Description, Field, Method, NamedType, Param, Type, TypeKind, parse_version,
};
use super::shape::{DeclaredErrors, Kind, WireType};
use super::{depth, kept, writer};
use crate::RpcError;

/// A trait object type whose trait has `#[wagon(description = "…")]`.
/// Implemented by the macro.
pub trait Described {
    /// The interface's name on the wire.
    #[doc(hidden)]
    const NAME: &'static str;
    /// The file the attribute names, as an absolute path.
    #[doc(hidden)]
    const FILE: &'static str;
    /// Describe each method, in declared order, to `collector`.
    #[doc(hidden)]
    fn describe_methods(collector: &mut Collector);
}

/// Why [`export`] wrote nothing.
#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
#[non_exhaustive]
pub enum ExportError {
    /// There is no file yet and no version was given.
    #[error(
        "{path} does not exist yet: the first export needs a version; call caravan_rpc::export::<dyn {interface}>(Some(\"1.0.0\")) (or the version you want)"
    )]
    VersionNeeded { path: String, interface: String },

    /// The version given is not `M.n.p` within the format's bounds.
    #[error("version: {reason}")]
    InvalidVersion { reason: String },

    /// No version was given and the existing file's version cannot be kept.
    #[error(
        "{path}: the file's version cannot be kept: {reason}; nothing was written; an export given no version keeps the version the file states in its top-level \"version\" string, and an export given a version writes that version over the file's, so give one only to publish it"
    )]
    FileVersion { path: String, reason: String },

    /// The code states something a description cannot, or a description
    /// the ordinary build would refuse (a path deeper than Rust typed
    /// bindings support, with the build's own sentence). The message names
    /// the interface, the method and the parameter, the result, an error's
    /// details, or the named type and the field, and what is wrong.
    #[error("{0}")]
    Unsupported(String),

    /// A file could not be read or written.
    #[error("cannot {action} {path}: {reason}")]
    Io {
        action: &'static str,
        path: String,
        reason: String,
    },

    /// No version was given, and each time the export was about to replace
    /// the file, its bytes were no longer the ones the version was read
    /// from: another program kept writing it.
    #[error(
        "{path}: the file kept changing while it was exported: {attempts} times its bytes changed between the read of its version and the writing of the description; nothing was written"
    )]
    FileChanging { path: String, attempts: usize },

    /// The export was about to replace the file and could not take the
    /// description lock in its directory: the lock file could not be created
    /// or opened, is not a regular file, or the system refused the lock.
    /// Nothing is written without the lock.
    #[error(
        "cannot write {path}: the description lock {lock} could not be taken ({reason}); nothing was written"
    )]
    LockUnavailable {
        path: String,
        lock: String,
        reason: String,
    },
}

/// Write the description of `T`'s trait to the file its attribute names, with
/// `version`, or with the existing file's version when `version` is `None`, and
/// return the file's path.
///
/// With no file there and no `version` it refuses
/// ([`ExportError::VersionNeeded`]). A file already holding the bytes to be
/// written is left alone.
pub fn export<T: ?Sized + Described>(version: Option<&str>) -> Result<PathBuf, ExportError> {
    export_to::<T>(Path::new(T::FILE), version)
}

/// [`export`], writing to `path` instead of the file the attribute names.
///
/// When another process holds the description lock, it says so once on
/// standard error ([`waiting_line`]) and waits, with no time limit, until
/// the lock is released.
#[doc(hidden)]
pub fn export_to<T: ?Sized + Described>(
    path: &Path,
    version: Option<&str>,
) -> Result<PathBuf, ExportError> {
    let mut told = false;
    export_watched::<T>(path, version, &mut |step| {
        if step == Step::Waiting && !told {
            told = true;
            eprintln!("{}", waiting_line(path));
        }
    })
}

/// The line an export prints on standard error when it finds the lock of
/// the destination `path` held and starts to wait for it.
#[doc(hidden)]
pub fn waiting_line(path: &Path) -> String {
    let lock = lock_file(path).map_or_else(|| path.display().to_string(), |l| l.display().to_string());
    format!("{lock}: another process holds this description lock; waiting until it is released")
}

/// A point an export passes, told to the `watch` of [`export_watched`].
#[doc(hidden)]
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
#[non_exhaustive]
pub enum Step {
    /// Another export holds the destination's lock; this one waits for it.
    Waiting,
    /// The lock is taken; on Unix, whether the file locked is still the one
    /// at the lock file's name is checked next.
    Locked,
    /// The version is chosen, read from the file or given, inside the
    /// destination's critical section; the description is built next.
    Chosen,
    /// The temporary file is made and empty, and its bytes are written next,
    /// with nothing done to it in between: its permissions now are the ones
    /// it has when it first holds the description's bytes.
    Filling,
    /// The file is about to be replaced: the second read is done and the
    /// temporary file is written; the rename comes next, under the lock.
    Replacing,
}

/// How many times an export given no version starts over from the read when
/// the file has changed by the time it would replace it.
const ATTEMPTS: usize = 8;

/// [`export_to`], telling `watch` each [`Step`] it passes: a seam for tests,
/// which pause an export there.
///
/// From before the first read of the file to its replacement, an export
/// holds the destination's lock ([`lock_file`]), so commands that share it
/// run one after the other. An export that cannot take it goes on only to
/// see whether there is anything to write: when the file already holds its
/// bytes it succeeds, and when it would replace the file it fails before
/// making the temporary file ([`ExportError::LockUnavailable`]). An export
/// given no version also reads the file again just before it replaces it,
/// and starts over from the read when the bytes are not the ones its version
/// was read from: that catches a writer that does not take the lock, unless
/// it writes between that second read and the rename.
///
/// When the destination's directory does not exist, there is no lock yet and
/// no file: the export decides first whether it will write, so one that
/// refuses creates nothing. Once it is about to write, it creates the
/// directory, takes the lock in it, and starts over from the read under the
/// lock, since another command may have written meanwhile.
///
/// A path whose file name is the lock file's is refused before anything is
/// done: that file is the description lock, never a description.
#[doc(hidden)]
pub fn export_watched<T: ?Sized + Described>(
    path: &Path,
    version: Option<&str>,
    watch: &mut dyn FnMut(Step),
) -> Result<PathBuf, ExportError> {
    let path = path.to_path_buf();
    let shown = path.display().to_string();
    if !names_no_file(&path) && path.file_name() == Some(std::ffi::OsStr::new(LOCK_NAME)) {
        return Err(ExportError::Io {
            action: "write",
            path: shown,
            reason: format!(
                "{LOCK_NAME} is the name of the description lock, not of a description; nothing was done"
            ),
        });
    }
    let mut lock = DestinationLock::take(&path, watch);

    let mut changed = 0;
    loop {
        // Only a regular file is read, given a version or not: a FIFO at the
        // destination would keep the export, holding the lock, waiting
        // forever. A directory keeps the system's own words, below.
        if is_special(&path) {
            return Err(ExportError::Io {
                action: "read",
                path: shown,
                reason: NOT_REGULAR.to_string(),
            });
        }
        let before = read_destination(&path);
        let (chosen, read_from) = match (version, before) {
            (Some(v), _) => (v.to_string(), None),
            (None, Ok(Some(bytes))) => (kept_version(&shown, &bytes)?, Some(bytes)),
            (None, Ok(None)) => {
                return Err(ExportError::VersionNeeded {
                    path: shown,
                    interface: T::NAME.to_string(),
                });
            }
            (None, Err(e)) => return Err(io("read", &shown, &e)),
        };
        watch(Step::Chosen);
        let description = describe::<T>(&chosen)?;
        if let Some(refusal) = too_deep(&description) {
            return Err(ExportError::Unsupported(refusal));
        }
        let bytes = writer::write(&description)
            .map_err(|e| ExportError::Unsupported(format!("{}: {e}", T::NAME)))?;

        let now = read_destination(&path).ok().flatten();
        if now.as_deref() == Some(bytes.as_slice()) {
            return Ok(path);
        }
        if read_from.is_some() && now != read_from {
            changed += 1;
            if changed == ATTEMPTS {
                return Err(ExportError::FileChanging {
                    path: shown,
                    attempts: ATTEMPTS,
                });
            }
            continue;
        }
        // About to write into a directory that does not exist yet: make it,
        // take the lock in it, and start over from the read under the lock.
        if let DestinationLock::Absent = lock {
            lock = match std::fs::create_dir_all(directory_of(&path)) {
                Ok(()) => DestinationLock::take(&path, watch),
                Err(e) => DestinationLock::Unavailable {
                    lock: lock_file(&path),
                    reason: e.to_string(),
                },
            };
            continue;
        }
        // About to replace the file. Without the lock nothing is written,
        // and nothing more is asked: the lock comes before any step of a
        // write, and its failure is the reason this export cannot write.
        lock.may_write(&shown)?;
        // A description this process may not write is not replaced, although
        // a rename over it would succeed. A plain open for writing, closed at
        // once; an export with nothing to write does not ask.
        if is_special(&path) {
            return Err(ExportError::Io {
                action: "read",
                path: shown,
                reason: NOT_REGULAR.to_string(),
            });
        }
        if let Err(e) = std::fs::OpenOptions::new().write(true).open(&path)
            && e.kind() != std::io::ErrorKind::NotFound
        {
            return Err(io("write", &shown, &e));
        }
        write_file(&path, &bytes, watch)?;
        return Ok(path);
    }
}

/// Whether something other than a regular file or a directory is at `path`,
/// following links: a FIFO, a socket, a device. It is never opened.
fn is_special(path: &Path) -> bool {
    std::fs::metadata(path).is_ok_and(|meta| !meta.is_file() && !meta.is_dir())
}

/// The destination's bytes, or `None` when there is no file. Only a regular
/// file is opened ([`is_special`]); a directory gives the system's error.
fn read_destination(path: &Path) -> std::io::Result<Option<Vec<u8>>> {
    if is_special(path) {
        return Err(std::io::Error::other(NOT_REGULAR));
    }
    match std::fs::read(path) {
        Ok(bytes) => Ok(Some(bytes)),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(None),
        Err(e) => Err(e),
    }
}

/// The lock file's name, the same in every directory and for every tool that
/// takes the lock.
const LOCK_NAME: &str = ".caravan-description.lock";

/// The directory part of `path` as written, or `.` when there is none.
fn directory_of(path: &Path) -> &Path {
    match path.parent() {
        Some(dir) if !dir.as_os_str().is_empty() => dir,
        _ => Path::new("."),
    }
}

/// The lock file of the destination `path`, by the rule stated in
/// `conformance/describe/README.md`, which the Python SDK's commands and the
/// conformance kit's formatter follow too: `.caravan-description.lock` in
/// the destination's directory, the directory part of `path` exactly as it
/// is written (`.` when there is none). It is opened as written, and the
/// system resolves links and `..` as it opens it, so every spelling of one
/// directory reaches one lock file, and two descriptions in one directory
/// share it. `None` when the path names no file.
///
/// On Unix an export removes the lock file when it is done with it; one
/// killed while it held it leaves it, empty and unlocked, for the next
/// export, which takes it and removes it. On Windows it stays.
#[doc(hidden)]
pub fn lock_file(path: &Path) -> Option<PathBuf> {
    if names_no_file(path) {
        return None;
    }
    Some(directory_of(path).join(LOCK_NAME))
}

/// Whether `path`, as written, names no file: it is empty, ends in a
/// separator, or its last component is `.` or `..`. [`Path::file_name`]
/// alone would name the directory before a trailing `.` or separator.
fn names_no_file(path: &Path) -> bool {
    let bytes = path.as_os_str().as_encoded_bytes();
    let separator = |b: &u8| *b == b'/' || (cfg!(windows) && *b == b'\\');
    match bytes.last() {
        None => return true,
        Some(last) if separator(last) => return true,
        Some(_) => {}
    }
    let last = bytes.rsplit(separator).next().unwrap_or(bytes);
    last == b"." || last == b".."
}

/// An exclusive lock on a destination's [`lock_file`], held until dropped;
/// the system releases it too when the process ends. Dropped, it removes the
/// lock file on Unix, then closes it, whatever way the export ends.
///
/// When the lock cannot be taken, the export goes on without changing
/// anything: [`DestinationLock::may_write`] refuses the replacement.
enum DestinationLock {
    Held {
        /// Removed on Unix when dropped; kept elsewhere.
        #[cfg_attr(not(unix), allow(dead_code))]
        lock: PathBuf,
        // Closed when the lock is dropped, after the lock file is removed.
        _file: std::fs::File,
    },
    Unavailable {
        /// The lock file, or `None` when the path names no file.
        lock: Option<PathBuf>,
        /// Why it could not be taken, in the system's words.
        reason: String,
    },
    /// The destination's directory does not exist yet, so neither does the
    /// lock file nor the destination: the export makes the directory and
    /// takes the lock only once it is about to write.
    Absent,
}

/// The reason given when what is at the lock file's name, or at the
/// destination, is not a regular file.
const NOT_REGULAR: &str = "not a regular file";

/// The lock file at `lock`, opened, when it is a regular file or there is
/// nothing there yet: created readable and writable by every user before the
/// process's mask, or, when the process may not open it for writing, opened
/// for reading only, without creating it. What the name leads to is looked
/// at first, following links: anything but a regular file (a directory, a
/// FIFO, a socket, a device) is not opened, since opening a FIFO waits
/// forever. A lock file is empty, since no command writes to it: a file
/// with bytes in it (a description reached through a link, for one) is not
/// a lock file, is never removed, and the lock cannot be taken. The error is
/// the reason the lock cannot be taken.
fn open_lock_file(lock: &Path) -> Result<std::fs::File, String> {
    match std::fs::metadata(lock) {
        Ok(meta) if !meta.is_file() => return Err(NOT_REGULAR.to_string()),
        Ok(meta) if meta.len() != 0 => return Err(NOT_EMPTY.to_string()),
        Ok(_) => {}
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
        Err(e) => return Err(e.to_string()),
    }
    let mut options = std::fs::OpenOptions::new();
    options.read(true).write(true).create(true).truncate(false);
    // Readable and writable by every user before the process's mask, so
    // another user's command can open it and take the lock.
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o666);
    let file = match options.open(lock) {
        Ok(file) => file,
        // The first refusal is the reason: in a directory this process may
        // not write, the read-only open finds no file.
        Err(e) if e.kind() == std::io::ErrorKind::PermissionDenied => {
            std::fs::File::open(lock).map_err(|_| e.to_string())?
        }
        Err(e) => return Err(e.to_string()),
    };
    // Something else may have been put there since it was looked at.
    match file.metadata() {
        Ok(meta) if meta.is_file() && meta.len() == 0 => Ok(file),
        Ok(meta) if meta.is_file() => Err(NOT_EMPTY.to_string()),
        _ => Err(NOT_REGULAR.to_string()),
    }
}

/// The reason given when the file at the lock file's name holds bytes.
const NOT_EMPTY: &str = "not an empty file";

/// Whether `file`, locked, is still the file at the name `lock`: the same
/// device and inode. A holder that is done removes the lock file, and a
/// command that waited on it then holds the lock of a file no other command
/// will open. On Unix only: elsewhere the lock file is not removed.
#[cfg(unix)]
fn still_the_lock_file(file: &std::fs::File, lock: &Path) -> std::io::Result<bool> {
    use std::os::unix::fs::MetadataExt as _;
    let open = file.metadata()?;
    match std::fs::metadata(lock) {
        Ok(now) => Ok(now.dev() == open.dev() && now.ino() == open.ino()),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(false),
        Err(e) => Err(e),
    }
}

#[cfg(not(unix))]
fn still_the_lock_file(_: &std::fs::File, _: &Path) -> std::io::Result<bool> {
    Ok(true)
}

impl DestinationLock {
    /// Take the lock of the destination `path`, before the export first
    /// reads it: open the lock file, lock it, waiting with no time limit when
    /// another command holds it, and start again when the file locked is no
    /// longer the lock file. When the destination's directory does not
    /// exist, nothing is made here ([`DestinationLock::Absent`]).
    fn take(path: &Path, watch: &mut dyn FnMut(Step)) -> Self {
        let Some(lock) = lock_file(path) else {
            return DestinationLock::Unavailable {
                lock: None,
                reason: "the path names no file".to_string(),
            };
        };
        let unavailable = |lock: PathBuf, reason: String| DestinationLock::Unavailable {
            lock: Some(lock),
            reason,
        };
        if !directory_of(path).is_dir() {
            return DestinationLock::Absent;
        }
        loop {
            let file = match open_lock_file(&lock) {
                Ok(file) => file,
                Err(reason) => return unavailable(lock, reason),
            };
            match file.try_lock() {
                Ok(()) => {}
                Err(std::fs::TryLockError::WouldBlock) => {
                    watch(Step::Waiting);
                    if let Err(e) = file.lock() {
                        return unavailable(lock, e.to_string());
                    }
                }
                Err(std::fs::TryLockError::Error(e)) => return unavailable(lock, e.to_string()),
            }
            watch(Step::Locked);
            match still_the_lock_file(&file, &lock) {
                Ok(true) => return DestinationLock::Held { lock, _file: file },
                // Removed, or replaced by a new one, while this waited:
                // closed, and opened again.
                Ok(false) => {}
                Err(e) => return unavailable(lock, e.to_string()),
            }
        }
    }

    /// Whether the export may replace `shown`: only under the lock.
    fn may_write(&self, shown: &str) -> Result<(), ExportError> {
        match self {
            DestinationLock::Held { .. } => Ok(()),
            DestinationLock::Unavailable {
                lock: Some(lock),
                reason,
            } => Err(ExportError::LockUnavailable {
                path: shown.to_string(),
                lock: lock.display().to_string(),
                reason: reason.clone(),
            }),
            DestinationLock::Unavailable { lock: None, reason } => Err(ExportError::Io {
                action: "write",
                path: shown.to_string(),
                reason: reason.clone(),
            }),
            // The export makes the directory and takes the lock before it
            // asks; without them it does not write.
            DestinationLock::Absent => Err(ExportError::Io {
                action: "write",
                path: shown.to_string(),
                reason: "its directory does not exist".to_string(),
            }),
        }
    }
}

impl Drop for DestinationLock {
    fn drop(&mut self) {
        // Removed while still locked, then closed: a command waiting on it
        // finds, once it holds it, that it is no longer the lock file.
        #[cfg(unix)]
        if let DestinationLock::Held { lock, .. } = self {
            let _ = std::fs::remove_file(lock);
        }
    }
}

/// The description of `T`'s trait at `version`, as the code states it and
/// checked against the format's rules: what [`export`] writes, before the
/// build's depth limit is applied to it.
#[doc(hidden)]
pub fn describe<T: ?Sized + Described>(version: &str) -> Result<Description, ExportError> {
    parse_version(version).map_err(|reason| ExportError::InvalidVersion { reason })?;
    let mut collector = Collector::new(T::NAME);
    T::describe_methods(&mut collector);
    let description = collector.finish(version)?;
    description
        .validate()
        .map_err(|e| ExportError::Unsupported(format!("{}: {e}", T::NAME)))?;
    Ok(description)
}

/// The ordinary build's refusal of a description with a path deeper than
/// Rust typed bindings support, or `None`: one line per parameter, result or
/// error's details, `<interface>: <where it starts>: <the build's sentence>`.
fn too_deep(description: &Description) -> Option<String> {
    let deep = depth::deep_paths(description);
    if deep.is_empty() {
        return None;
    }
    let lines: Vec<String> = deep
        .iter()
        .map(|d| format!("{}: {}: {}", description.name, d.start, d.message))
        .collect();
    Some(lines.join("\n"))
}

/// The version an export given no version keeps from an existing file's
/// bytes: the rule of `interface/kept.rs`, then the version grammar.
fn kept_version(path: &str, bytes: &[u8]) -> Result<String, ExportError> {
    let fault = |reason: String| ExportError::FileVersion {
        path: path.to_string(),
        reason,
    };
    let text = kept::stated_version(bytes).map_err(fault)?;
    parse_version(&text).map_err(fault)?;
    Ok(text)
}

fn io(action: &'static str, path: &str, e: &std::io::Error) -> ExportError {
    ExportError::Io {
        action,
        path: path.to_string(),
        reason: e.to_string(),
    }
}

/// The permission bits (`rwx` for user, group and others) of the file at
/// `path` that an export replaces, or `None` when there is no file yet. On
/// Unix only: elsewhere [`std::fs::Permissions`] carries only the read-only
/// flag, nothing is copied, and this is `None`.
fn kept_mode(path: &Path) -> std::io::Result<Option<u32>> {
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt as _;
        match std::fs::metadata(path) {
            Ok(meta) => Ok(Some(meta.permissions().mode() & 0o777)),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(None),
            Err(e) => Err(e),
        }
    }
    #[cfg(not(unix))]
    {
        let _ = path;
        Ok(None)
    }
}

/// Give `file` the permission bits `mode`, when there are any to give.
fn give_mode(file: &std::fs::File, mode: Option<u32>) -> std::io::Result<()> {
    #[cfg(unix)]
    if let Some(bits) = mode {
        use std::os::unix::fs::PermissionsExt as _;
        return file.set_permissions(std::fs::Permissions::from_mode(bits));
    }
    let _ = (file, mode);
    Ok(())
}

/// Write `bytes` to `path` through a temporary file of this export's own
/// beside it, then rename that file into place, so a reader of `path` sees the
/// old bytes or the new ones and never part of a file.
///
/// The temporary file is created with `create_new` in the destination's
/// directory, under a name made of the process id, a counter of this
/// process's exports and the time, so two exports, in threads or processes,
/// never share one, and whose length does not depend on the destination's
/// name, so any name the file system accepts for the destination can be
/// written; on any failure it is removed.
///
/// When `path` is a symbolic link, the rename replaces the link itself with
/// a regular file holding the description, and the file the link pointed to
/// keeps its old bytes.
///
/// The temporary file never holds the description's bytes with permissions
/// broader than those of the file it replaces: for an existing file it is
/// created with mode 0600 and given that file's permission bits
/// ([`kept_mode`]) before anything is written to it; a new file is created
/// with the process's default, its final mode. Failing to read or give them
/// is a failure to write. `watch` is told [`Step::Filling`] immediately
/// before the bytes are written, and [`Step::Replacing`] immediately before
/// the rename.
///
/// The destination's directory exists: the export made it, when it was
/// missing, before it took the lock. Once renamed, the file's modification
/// time is set to now.
fn write_file(
    path: &Path,
    bytes: &[u8],
    watch: &mut dyn FnMut(Step),
) -> Result<(), ExportError> {
    use std::io::Write as _;
    use std::sync::atomic::{AtomicU64, Ordering};

    static EXPORTS: AtomicU64 = AtomicU64::new(0);

    let shown = path.display().to_string();
    let dir = directory_of(path);
    let mode = kept_mode(path).map_err(|e| io("write", &shown, &e))?;
    let mut options = std::fs::OpenOptions::new();
    options.write(true).create_new(true);
    #[cfg(unix)]
    if mode.is_some() {
        std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o600);
    }
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or(0, |d| d.subsec_nanos());
    let (temporary, mut file) = loop {
        let n = EXPORTS.fetch_add(1, Ordering::Relaxed);
        let candidate = dir.join(format!(
            ".caravan-export.{}.{n}.{nanos}.tmp",
            std::process::id()
        ));
        match options.open(&candidate) {
            Ok(file) => break (candidate, file),
            // Left behind by a process that ended mid-export and had this id.
            Err(e) if e.kind() == std::io::ErrorKind::AlreadyExists => continue,
            Err(e) => return Err(io("write", &shown, &e)),
        }
    };
    let written = give_mode(&file, mode)
        .and_then(|()| {
            watch(Step::Filling);
            file.write_all(bytes)
        })
        .and_then(|()| file.sync_all())
        .and_then(|()| {
            watch(Step::Replacing);
            std::fs::rename(&temporary, path)
        });
    // The bytes were written before the rename: a build that started in
    // between would find the replaced description older than itself and
    // keep what it compiled. Its modification time is set to now, through
    // the handle still open; the file is already replaced, so a failure is
    // ignored.
    if written.is_ok() {
        let _ = file.set_modified(std::time::SystemTime::now());
    }
    drop(file);
    if let Err(e) = written {
        let _ = std::fs::remove_file(&temporary);
        return Err(io("write", &shown, &e));
    }
    Ok(())
}

// ---------------------------------------------------------------------------
// The collector
// ---------------------------------------------------------------------------

/// Describes one type of Rust: the interface description's type for it, with
/// the named types it reaches queued on the collector. Implemented for the
/// types the wire carries and by `#[derive(WireShape)]`.
#[diagnostic::on_unimplemented(
    message = "`{Self}` cannot be described, so it cannot be exported in a described wagon",
    label = "no description",
    note = "derive `caravan_rpc::WireShape` on each struct and enum the wagon names; the wire also carries `bool`, integers, `f32`, `f64`, `String`, bytes (`caravan_rpc::Bytes`; `Vec<u8>` only in a parameter or a result), `Vec<T>`, `HashMap<String, T>`, `BTreeMap<String, T>`, `Option<T>` and `Box<T>`"
)]
pub trait Describe: WireType + 'static {
    /// The description's type for `Self`.
    fn describe(collector: &mut Collector) -> Type;
}

/// Describes a method's error type: the declared errors it lists. Implemented
/// by `#[derive(WagonError)]`, and for `RpcError`, which declares none.
pub trait DescribeErrors: DeclaredErrors {
    /// Declare each of the type's errors on `collector`, and return their names.
    fn describe_errors(collector: &mut Collector) -> Vec<String>;
}

impl DescribeErrors for RpcError {
    fn describe_errors(_: &mut Collector) -> Vec<String> {
        Vec::new()
    }
}

type DescribeFn = fn(&mut Collector) -> Type;
type BuildFn = fn(&mut Collector) -> NamedType;

/// Builds a [`Description`] from what the generated code reports, and keeps
/// the first thing the format cannot state.
pub struct Collector {
    interface: &'static str,
    /// Where the walk is, for messages.
    at: String,
    problem: Option<String>,
    methods: Vec<Method>,
    method: Option<Method>,
    errors: BTreeMap<String, (DeclaredError, String)>,
    types: BTreeMap<String, NamedType>,
    owners: BTreeMap<&'static str, (TypeId, &'static str)>,
    queue: VecDeque<(&'static str, BuildFn)>,
}

impl Collector {
    fn new(interface: &'static str) -> Self {
        Collector {
            interface,
            at: String::from("interface"),
            problem: None,
            methods: Vec::new(),
            method: None,
            errors: BTreeMap::new(),
            types: BTreeMap::new(),
            owners: BTreeMap::new(),
            queue: VecDeque::new(),
        }
    }

    /// Record that the code states something a description cannot, at the
    /// current place. Only the first is kept.
    #[doc(hidden)]
    pub fn refuse(&mut self, message: &str) {
        if self.problem.is_none() {
            self.problem = Some(format!("{}: {}: {message}", self.interface, self.at));
        }
    }

    /// Start describing the method with wire name `name`.
    #[doc(hidden)]
    pub fn begin_method(&mut self, name: &str) {
        self.at = format!("method {name}");
        self.method = Some(Method {
            name: name.to_string(),
            params: Vec::new(),
            result: None,
            errors: Vec::new(),
        });
    }

    /// The current method's next parameter.
    #[doc(hidden)]
    pub fn param(&mut self, name: &str, describe: DescribeFn, default: Option<Value>) {
        let method = self.method_name();
        self.at = format!("method {method}, parameter {name}");
        let schema = describe(self);
        if let Some(m) = self.method.as_mut() {
            m.params.push(Param {
                name: name.to_string(),
                schema,
                default,
            });
        }
    }

    /// The current method's result; a method that returns nothing does not
    /// call this.
    #[doc(hidden)]
    pub fn result(&mut self, describe: DescribeFn) {
        let method = self.method_name();
        self.at = format!("method {method}, result");
        let schema = describe(self);
        if let Some(m) = self.method.as_mut() {
            m.result = Some(schema);
        }
    }

    /// The errors the current method's error type declares.
    #[doc(hidden)]
    pub fn method_errors(&mut self, describe: fn(&mut Collector) -> Vec<String>) {
        let method = self.method_name();
        self.at = format!("method {method}, errors");
        let names = describe(self);
        if let Some(m) = self.method.as_mut() {
            m.errors = names;
        }
    }

    /// Finish the current method.
    #[doc(hidden)]
    pub fn end_method(&mut self) {
        if let Some(m) = self.method.take() {
            self.methods.push(m);
        }
    }

    fn method_name(&self) -> String {
        self.method
            .as_ref()
            .map(|m| m.name.clone())
            .unwrap_or_default()
    }

    /// A declared error with wire name `name`, with the details type
    /// `details` describes, if any. Returns the name. Two error types may
    /// declare one name only when they agree on its details.
    #[doc(hidden)]
    pub fn declared_error(&mut self, name: &str, details: Option<DescribeFn>) -> String {
        let method = self.method_name();
        self.at = format!("method {method}, error {name}");
        let details = details.map(|describe| {
            self.at = format!("error {name}, details");
            describe(self)
        });
        if let Some(d) = &details
            && d.nullable
        {
            self.refuse(
                "a details type is not nullable (details: null means no details), and this one is an Option",
            );
        }
        let declared = DeclaredError { details };
        match self.errors.get(name) {
            Some((known, first)) if *known != declared => {
                let first = first.clone();
                self.refuse(&format!(
                    "the error {name} has different details here and in method {first}; one name declares one thing"
                ));
            }
            Some(_) => {}
            None => {
                self.errors.insert(name.to_string(), (declared, method));
            }
        }
        name.to_string()
    }

    /// A reference to the named type `T` (`name` in the description). The
    /// first time `T` is reached it is queued; `build` describes its fields or
    /// values later.
    #[doc(hidden)]
    pub fn named<T: 'static>(&mut self, name: &'static str, build: BuildFn) -> Type {
        let id = TypeId::of::<T>();
        match self.owners.get(name) {
            None => {
                self.owners.insert(name, (id, std::any::type_name::<T>()));
                self.queue.push_back((name, build));
            }
            Some((owner, _)) if *owner == id => {}
            Some((_, other)) => {
                let message = format!(
                    "two types are named {name} (`{other}` and `{}`); rename one with #[wire(name = \"...\")]",
                    std::any::type_name::<T>()
                );
                self.refuse(&message);
            }
        }
        Type::new(TypeKind::Ref(name.to_string()))
    }

    /// A field of the struct being described.
    #[doc(hidden)]
    pub fn field(&mut self, name: &str, required: bool, describe: DescribeFn) -> Field {
        let owner = self.at.clone();
        self.at = format!("{owner}, field {name}");
        let schema = describe(self);
        self.at = owner;
        Field {
            name: name.to_string(),
            schema,
            required,
        }
    }

    /// Describe every queued named type, then assemble the description.
    fn finish(mut self, version: &str) -> Result<Description, ExportError> {
        while let Some((name, build)) = self.queue.pop_front() {
            self.at = format!("type {name}");
            let named = build(&mut self);
            self.types.insert(name.to_string(), named);
        }
        if let Some(problem) = self.problem {
            return Err(ExportError::Unsupported(problem));
        }
        Ok(Description {
            name: self.interface.to_string(),
            version: version.to_string(),
            methods: self.methods,
            errors: self
                .errors
                .into_iter()
                .map(|(name, (declared, _))| (name, declared))
                .collect(),
            types: self.types,
        })
    }
}

// ---------------------------------------------------------------------------
// The types the wire carries
// ---------------------------------------------------------------------------

macro_rules! leaf {
    ($kind:ident: $($ty:ty),*) => {
        $(
            impl Describe for $ty {
                fn describe(_: &mut Collector) -> Type {
                    Type::new(TypeKind::$kind)
                }
            }
        )*
    };
}

leaf!(Boolean: bool);
leaf!(Integer: i8, i16, i32, i64, isize, u8, u16, u32, u64, usize);
leaf!(Number: f32, f64);
leaf!(String: String);
leaf!(Bytes: crate::codec::Bytes);

impl<T: Describe> Describe for Vec<T> {
    fn describe(c: &mut Collector) -> Type {
        if <T as WireType>::IN_VEC.is(Kind::Bytes) {
            Type::new(TypeKind::Bytes)
        } else {
            Type::new(TypeKind::List(Box::new(T::describe(c))))
        }
    }
}

impl<V: Describe, S: 'static> Describe for std::collections::HashMap<String, V, S> {
    fn describe(c: &mut Collector) -> Type {
        Type::new(TypeKind::Map(Box::new(V::describe(c))))
    }
}

impl<V: Describe> Describe for std::collections::BTreeMap<String, V> {
    fn describe(c: &mut Collector) -> Type {
        Type::new(TypeKind::Map(Box::new(V::describe(c))))
    }
}

impl<T: Describe> Describe for Option<T> {
    fn describe(c: &mut Collector) -> Type {
        let inner = T::describe(c);
        if inner.nullable {
            c.refuse(
                "an Option inside an Option cannot be described: the wire cannot tell the two nulls apart; use one Option",
            );
        }
        inner.nullable()
    }
}

impl<T: Describe> Describe for Box<T> {
    fn describe(c: &mut Collector) -> Type {
        T::describe(c)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn kept_version_reads_only_the_version() {
        assert_eq!(
            kept_version("f", br#"{"version": "1.2.3", "x": 1}"#).unwrap(),
            "1.2.3"
        );
        assert_eq!(
            kept_version("f", b"\xEF\xBB\xBF{\"version\": \"2.0.0\"}").unwrap(),
            "2.0.0"
        );
        let no_member = kept_version("f", b"{}").unwrap_err();
        assert!(no_member.to_string().contains("no \"version\" string"));
        let bad = kept_version("f", br#"{"version": "1.2"}"#).unwrap_err();
        assert!(bad.to_string().contains("is not a version"));
        let not_json = kept_version("f", b"{").unwrap_err();
        assert_eq!(
            not_json.to_string(),
            "f: the file's version cannot be kept: the file is not JSON: a key was expected at line 1, column 2; nothing was written; an export given no version keeps the version the file states in its top-level \"version\" string, and an export given a version writes that version over the file's, so give one only to publish it"
        );
    }

    /// The bytes of a case of `testdata/interface/kept-version.txt`.
    fn unescape(text: &str) -> Vec<u8> {
        let b = text.as_bytes();
        let mut out = Vec::new();
        let mut i = 0;
        while i < b.len() {
            if b[i] != b'\\' {
                out.push(b[i]);
                i += 1;
                continue;
            }
            match b[i + 1] {
                b'\\' => out.push(b'\\'),
                b'n' => out.push(b'\n'),
                b'r' => out.push(b'\r'),
                b't' => out.push(b'\t'),
                b'x' => {
                    out.push(u8::from_str_radix(&text[i + 2..i + 4], 16).expect("two hex digits"));
                    i += 2;
                }
                other => panic!("no escape \\{}", other as char),
            }
            i += 2;
        }
        out
    }

    /// The shared table: the version the export keeps is the version the
    /// build reads, case by case.
    #[test]
    fn the_kept_version_is_read_by_the_shared_table() {
        let table = include_str!("../../../../../testdata/interface/kept-version.txt");
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("x.interface.json");
        let mut cases = 0;
        for line in table.lines().filter(|l| !l.starts_with('#')) {
            let (want, bytes) = line.split_once('\t').unwrap_or((line, ""));
            let want = (want != "-").then(|| want.to_string());
            let bytes = unescape(bytes);
            assert_eq!(kept_version("f", &bytes).ok(), want, "{line}");
            // An export given no version keeps that version, or refuses and
            // leaves the bytes.
            std::fs::write(&path, &bytes).unwrap();
            match &want {
                Some(version) => {
                    export_to::<Plain>(&path, None).unwrap();
                    let written = String::from_utf8(std::fs::read(&path).unwrap()).unwrap();
                    assert!(written.contains(&format!("\"version\": \"{version}\"")), "{line}");
                }
                None => {
                    let error = export_to::<Plain>(&path, None).unwrap_err();
                    assert!(matches!(error, ExportError::FileVersion { .. }), "{line}: {error}");
                    assert_eq!(std::fs::read(&path).unwrap(), bytes, "{line}");
                }
            }
            assert_eq!(names(dir.path()), vec!["x.interface.json"], "{line}");
            cases += 1;
        }
        assert!(cases > 90, "{cases}");
    }

    /// The rule is one file, the same in both crates.
    #[test]
    fn the_rule_is_the_builds_byte_for_byte() {
        assert_eq!(
            include_str!("kept.rs"),
            include_str!("../../../caravan-rpc-macros/src/kept.rs")
        );
    }

    #[test]
    fn a_deep_file_keeps_its_version() {
        let deep = format!(
            "{{\"x\": {}1{}, \"version\": \"4.5.6\"}}",
            "[".repeat(100_000),
            "]".repeat(100_000)
        );
        assert_eq!(kept_version("f", deep.as_bytes()).unwrap(), "4.5.6");
    }

    // Wagons described by hand, for the refusals of an export.

    fn integer(_: &mut Collector) -> Type {
        Type::new(TypeKind::Integer)
    }

    struct Refusing;
    impl Described for Refusing {
        const NAME: &'static str = "Refusing";
        const FILE: &'static str = "refusing.interface.json";
        fn describe_methods(c: &mut Collector) {
            c.begin_method("f");
            c.param(
                "value",
                |c| {
                    c.refuse("a form a description cannot state");
                    Type::new(TypeKind::Integer)
                },
                None,
            );
            c.end_method();
        }
    }

    /// `n` list levels around an integer.
    fn lists(n: usize) -> Type {
        let mut ty = Type::new(TypeKind::Integer);
        for _ in 0..n {
            ty = Type::new(TypeKind::List(Box::new(ty)));
        }
        ty
    }

    struct Deep;
    impl Described for Deep {
        const NAME: &'static str = "Deep";
        const FILE: &'static str = "deep.interface.json";
        fn describe_methods(c: &mut Collector) {
            c.begin_method("f");
            c.param("value", |_| lists(31), None);
            c.end_method();
        }
    }

    struct Shallow;
    impl Described for Shallow {
        const NAME: &'static str = "Deep";
        const FILE: &'static str = "deep.interface.json";
        fn describe_methods(c: &mut Collector) {
            c.begin_method("f");
            c.param("value", |_| lists(30), None);
            c.end_method();
        }
    }

    /// A recursive struct with a default nested past what the format allows:
    /// within the depth limit, refused by the writer.
    struct Tree;
    fn tree(c: &mut Collector) -> Type {
        c.named::<Tree>("Tree", |c| {
            NamedType::Struct(vec![c.field("next", true, |c| tree(c).nullable())])
        })
    }
    impl Described for Tree {
        const NAME: &'static str = "Forest";
        const FILE: &'static str = "forest.interface.json";
        fn describe_methods(c: &mut Collector) {
            let mut value = Value::Null;
            for _ in 0..300 {
                let mut next = serde_json::Map::new();
                next.insert(String::from("next"), value);
                value = Value::Object(next);
            }
            c.begin_method("f");
            c.param("value", tree, Some(value));
            c.end_method();
        }
    }

    struct Plain;
    impl Described for Plain {
        const NAME: &'static str = "Plain";
        const FILE: &'static str = "plain.interface.json";
        fn describe_methods(c: &mut Collector) {
            c.begin_method("f");
            c.param("value", integer, None);
            c.end_method();
        }
    }

    fn names(dir: &Path) -> Vec<String> {
        let mut names: Vec<String> = std::fs::read_dir(dir)
            .unwrap()
            .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
            .collect();
        names.sort();
        names
    }

    /// No refused export, of any kind, changes the file there or leaves a
    /// temporary file beside it.
    #[test]
    fn no_failing_export_changes_the_file_or_leaves_a_temporary_file() {
        type Run = fn(&Path) -> Result<PathBuf, ExportError>;
        let published = b"{\n  \"version\": \"2.0.0\"\n}\n".to_vec();
        let cases: [(&str, Vec<u8>, Run, fn(&ExportError) -> bool); 7] = [
            (
                "unsupported",
                published.clone(),
                |p| export_to::<Refusing>(p, None),
                |e| matches!(e, ExportError::Unsupported(m) if m.contains("a form a description cannot state")),
            ),
            (
                "invalid version",
                published.clone(),
                |p| export_to::<Plain>(p, Some("1.2")),
                |e| matches!(e, ExportError::InvalidVersion { .. }),
            ),
            (
                "file version",
                b"{\"version\": \"1.2\"}".to_vec(),
                |p| export_to::<Plain>(p, None),
                |e| matches!(e, ExportError::FileVersion { .. }),
            ),
            (
                "too deep, keeping the version",
                published.clone(),
                |p| export_to::<Deep>(p, None),
                |e| matches!(e, ExportError::Unsupported(m) if m.starts_with("Deep: method `f`, parameter `value`: the type nests 31 levels")),
            ),
            (
                "too deep, with a version",
                published.clone(),
                |p| export_to::<Deep>(p, Some("3.0.0")),
                |e| matches!(e, ExportError::Unsupported(m) if m.contains("nests 31 levels")),
            ),
            (
                "the writer",
                published.clone(),
                |p| export_to::<Tree>(p, None),
                |e| matches!(e, ExportError::Unsupported(m) if m.starts_with("Forest: ")),
            ),
            (
                "a directory where the file belongs",
                Vec::new(),
                |p| export_to::<Plain>(p, Some("1.0.0")),
                |e| matches!(e, ExportError::Io { action: "write", .. }),
            ),
        ];
        for (case, before, run, expected) in cases {
            let dir = tempfile::tempdir().unwrap();
            let path = dir.path().join("x.interface.json");
            if case.starts_with("a directory") {
                std::fs::create_dir(&path).unwrap();
            } else {
                std::fs::write(&path, &before).unwrap();
            }
            let error = run(&path).expect_err(case);
            assert!(expected(&error), "{case}: {error}");
            if !case.starts_with("a directory") {
                assert_eq!(std::fs::read(&path).unwrap(), before, "{case}");
            }
            assert_eq!(names(dir.path()), vec!["x.interface.json"], "{case}");
        }
    }

    /// At 30 levels an export writes; at 31, over that file, it refuses with
    /// the build's sentence and leaves the file as it was; with no file, it
    /// writes none.
    #[test]
    fn an_export_refuses_what_the_build_would_refuse_for_depth() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("deep.interface.json");
        export_to::<Shallow>(&path, Some("1.0.0")).unwrap();
        let working = std::fs::read(&path).unwrap();
        let error = export_to::<Deep>(&path, None).unwrap_err();
        assert_eq!(
            error.to_string(),
            "Deep: method `f`, parameter `value`: the type nests 31 levels, counting each list, map and nullable level and each struct it enters, and Rust typed bindings support at most 30 along one path; the description is valid, but deeper than this SDK supports"
        );
        assert_eq!(std::fs::read(&path).unwrap(), working);
        assert_eq!(names(dir.path()), vec!["deep.interface.json"]);
        std::fs::remove_file(&path).unwrap();
        export_to::<Deep>(&path, Some("1.0.0")).unwrap_err();
        assert!(names(dir.path()).is_empty());
        // The description the code states, as the export would have
        // written it, is the one the depth rule refuses.
        let description = describe::<Deep>("1.0.0").unwrap();
        assert_eq!(depth::deep_paths(&description).len(), 1);
    }

    /// A destination whose name is near the file system's limit is written:
    /// the temporary file's name does not grow with it.
    #[test]
    fn a_long_destination_name_is_written() {
        let dir = tempfile::tempdir().unwrap();
        let name = format!("{}.interface.json", "d".repeat(235));
        assert_eq!(name.len(), 250);
        let path = dir.path().join(&name);
        write_file(&path, b"first", &mut |_| {}).unwrap();
        assert_eq!(std::fs::read(&path).unwrap(), b"first");
        write_file(&path, b"second", &mut |_| {}).unwrap();
        assert_eq!(std::fs::read(&path).unwrap(), b"second");
        let names: Vec<String> = std::fs::read_dir(dir.path())
            .unwrap()
            .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
            .collect();
        assert_eq!(names, vec![name]);
    }
}
