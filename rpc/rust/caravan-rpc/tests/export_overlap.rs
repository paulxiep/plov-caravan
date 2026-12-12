//! Exports to one destination that overlap leave the file one of them would
//! leave if they ran one after the other.
//!
//! An export is paused at a seam ([`Step`]), inside the destination's
//! critical section, while another export, in a thread or in a process, or a
//! plain write of the file, runs; then it is resumed. Nothing here waits for
//! a time: each side tells the other where it is.
//!
//! The lock is `.caravan-description.lock` in the destination's directory;
//! the tests name it themselves ([`LOCK`]), without the code under test.

use std::fs;
use std::io::{BufRead, BufReader, Write as _};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::mpsc;
use std::time::Duration;

use caravan_rpc::__macro_support::export::{
    Collector, Described, Step, export_to, export_watched, lock_file,
};
use caravan_rpc::{ExportError, RpcError, wagon};

mod minimal {
    use super::*;

    #[wagon(description = "../../../../conformance/wire/testdata/canonical/accept/minimal.interface.json")]
    pub trait Sample: Send + Sync {
        fn ping(&self) -> Result<(), RpcError>;
    }
}

/// The interface `Sample` as other code states it: a method more.
struct Changed;
impl Described for Changed {
    const NAME: &'static str = "Sample";
    const FILE: &'static str = "sample.interface.json";
    fn describe_methods(c: &mut Collector) {
        c.begin_method("ping");
        c.end_method();
        c.begin_method("pong");
        c.end_method();
    }
}

/// The interface `Sample` as code states it that an export refuses.
struct Refused;
impl Described for Refused {
    const NAME: &'static str = "Sample";
    const FILE: &'static str = "sample.interface.json";
    fn describe_methods(c: &mut Collector) {
        c.begin_method("ping");
        c.refuse("a form a description cannot state");
        c.end_method();
    }
}

const NAME: &str = "sample.interface.json";

/// The lock file's name, in the destination's directory.
const LOCK: &str = ".caravan-description.lock";

const MINIMAL: &str = "{\n  \"format\": \"build.caravanserai.interface\",\n  \"methods\": [\n    {\n      \"name\": \"ping\",\n      \"params\": []\n    }\n  ],\n  \"name\": \"Sample\",\n  \"schemaVersion\": \"0.1.0\",\n  \"version\": \"VERSION\"\n}\n";

/// The description `Sample`'s code states, at `version`.
fn sample(version: &str) -> Vec<u8> {
    MINIMAL.replace("VERSION", version).into_bytes()
}

/// The description `Changed` states, at `version`.
fn changed(version: &str) -> Vec<u8> {
    let other = tempfile::tempdir().unwrap();
    let path = other.path().join(NAME);
    export_to::<Changed>(&path, Some(version)).unwrap();
    fs::read(&path).unwrap()
}

/// The names in `dir`, sorted.
fn names_in(dir: &Path) -> Vec<String> {
    let mut names: Vec<String> = fs::read_dir(dir)
        .unwrap()
        .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
        .collect();
    names.sort();
    names
}

/// A directory holding `Sample`'s description as published at 2.0.0.
fn published() -> (tempfile::TempDir, PathBuf) {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join(NAME);
    fs::write(&path, sample("2.0.0")).unwrap();
    (dir, path)
}

/// The message of an export that would replace `path` and could not take the
/// lock in its directory, for `reason`.
fn no_lock(path: &Path, reason: &str) -> String {
    format!(
        "cannot write {}: the description lock {} could not be taken ({reason}); nothing was written",
        path.display(),
        path.parent().unwrap().join(LOCK).display()
    )
}

type Outcome = Result<PathBuf, ExportError>;
type Run<'a> = Box<dyn FnOnce(&mut dyn FnMut(Step)) -> Outcome + Send + 'a>;

/// What an overlap of two exports came to.
struct Overlap {
    a: Outcome,
    b: Outcome,
    /// Whether `b` found the destination's lock held and waited for it.
    b_waited: bool,
}

const NO_ANSWER: Duration = Duration::from_secs(120);

/// `a` runs until it has chosen its version, and is paused there; `b` starts,
/// and `a` is resumed once `b` has either finished or found the lock held and
/// is waiting for it.
fn overlap(a: Run<'_>, b: Run<'_>) -> Overlap {
    overlap_at(Step::Chosen, a, b)
}

/// [`overlap`], with `a` paused the first time it reaches `at`. An `a` that
/// ends without reaching it (refused, or with its bytes already there) is not
/// paused, and `b` runs after it.
fn overlap_at(at: Step, a: Run<'_>, b: Run<'_>) -> Overlap {
    std::thread::scope(|s| {
        let (tell_test, told) = mpsc::channel::<&'static str>();
        let (resume_a, resumed) = mpsc::channel::<()>();
        let tell = tell_test.clone();
        let a = s.spawn(move || {
            let mut paused = false;
            let outcome = a(&mut |step| {
                if step == at && !paused {
                    paused = true;
                    tell.send("a paused").unwrap();
                    resumed.recv().unwrap();
                }
            });
            if !paused {
                tell.send("a done").unwrap();
            }
            outcome
        });
        let a_state = told.recv_timeout(NO_ANSWER).expect("a pauses or ends");
        assert!(a_state == "a paused" || a_state == "a done", "{a_state}");
        let tell = tell_test.clone();
        let b = s.spawn(move || {
            let waiting = tell.clone();
            let outcome = b(&mut |step| {
                if step == Step::Waiting {
                    waiting.send("b waits").unwrap();
                }
            });
            tell.send("b done").unwrap();
            outcome
        });
        let first = told.recv_timeout(NO_ANSWER).expect("b waits or finishes");
        // An `a` that was not paused has dropped its receiver.
        let _ = resume_a.send(());
        Overlap {
            a: a.join().unwrap(),
            b: b.join().unwrap(),
            b_waited: first == "b waits",
        }
    })
}

/// An export of one kind: given no version, the file's version, or a new
/// one, from `Sample`'s code or from changed code; or one that is refused.
#[derive(Clone, Copy, Debug, PartialEq)]
enum Kind {
    Keep { changed: bool },
    Same { changed: bool },
    Bump { changed: bool },
    Refused,
}

const KINDS: [Kind; 7] = [
    Kind::Keep { changed: false },
    Kind::Keep { changed: true },
    Kind::Same { changed: false },
    Kind::Same { changed: true },
    Kind::Bump { changed: false },
    Kind::Bump { changed: true },
    Kind::Refused,
];

fn run(kind: Kind, path: &Path, watch: &mut dyn FnMut(Step)) -> Outcome {
    let version = match kind {
        Kind::Keep { .. } | Kind::Refused => None,
        Kind::Same { .. } => Some("2.0.0"),
        Kind::Bump { .. } => Some("3.0.0"),
    };
    match kind {
        Kind::Refused => export_watched::<Refused>(path, version, watch),
        Kind::Keep { changed: true } | Kind::Same { changed: true } | Kind::Bump { changed: true } => {
            export_watched::<Changed>(path, version, watch)
        }
        _ => export_watched::<dyn minimal::Sample>(path, version, watch),
    }
}

fn runs<'a>(kind: Kind, path: &'a Path) -> Run<'a> {
    Box::new(move |watch| run(kind, path, watch))
}

/// The file `first` then `second` leave, run one after the other over the
/// published file.
fn serial(first: Kind, second: Kind) -> Option<Vec<u8>> {
    let (_dir, path) = published();
    let _ = run(first, &path, &mut |_| {});
    let _ = run(second, &path, &mut |_| {});
    fs::read(&path).ok()
}

/// The case first reported, in one process: an export given no version reads
/// 2.0.0 and is paused; an export given 3.0.0 runs. The bump survives, and
/// the second export waited for the first's lock.
#[test]
fn a_bump_during_an_export_that_keeps_the_version_survives() {
    let (dir, path) = published();
    let o = overlap(runs(Kind::Keep { changed: false }, &path), runs(Kind::Bump { changed: false }, &path));
    assert_eq!(o.a.unwrap(), path);
    assert_eq!(o.b.unwrap(), path);
    assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"), "the bump was undone");
    assert!(o.b_waited, "the bump did not wait for the destination's lock");
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// A writer that takes no lock replaces the file while an export given no
/// version is paused: the export reads the file again, starts over from the
/// read, and keeps the new file's version.
#[test]
fn a_plain_write_during_an_export_that_keeps_the_version_is_kept() {
    let (dir, path) = published();
    let written = changed("3.0.0");
    assert_ne!(written, sample("3.0.0"));

    let (tell, told) = mpsc::channel::<()>();
    let (resume, resumed) = mpsc::channel::<()>();
    let target = path.as_path();
    let chosen = std::thread::scope(|s| {
        let export = s.spawn(move || {
            let mut chosen = 0;
            let outcome = export_watched::<dyn minimal::Sample>(target, None, &mut |step| {
                if step == Step::Chosen {
                    chosen += 1;
                    if chosen == 1 {
                        tell.send(()).unwrap();
                        resumed.recv().unwrap();
                    }
                }
            });
            (outcome, chosen)
        });
        told.recv_timeout(NO_ANSWER).expect("the export reaches the seam");
        fs::write(&path, &written).unwrap();
        resume.send(()).unwrap();
        let (outcome, chosen) = export.join().unwrap();
        assert_eq!(outcome.unwrap(), path);
        chosen
    });
    // One after the other: the write, then the export, which keeps 3.0.0.
    assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"), "the export undid the write");
    assert_eq!(chosen, 2, "the export did not start over from the read");
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// A file that changes each time the export would replace it: after a few
/// attempts the export says so and writes nothing.
#[test]
fn a_file_that_keeps_changing_is_not_written() {
    let (dir, path) = published();
    let mut n = 0;
    let error = export_watched::<dyn minimal::Sample>(&path, None, &mut |step| {
        if step == Step::Chosen {
            n += 1;
            fs::write(&path, sample(&format!("3.0.{n}"))).unwrap();
        }
    })
    .unwrap_err();
    assert_eq!(
        error.to_string(),
        format!(
            "{}: the file kept changing while it was exported: 8 times its bytes changed between the read of its version and the writing of the description; nothing was written",
            path.display()
        )
    );
    assert_eq!(fs::read(&path).unwrap(), sample(&format!("3.0.{n}")));
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// Every ordered pair of export kinds, the first paused after it has chosen
/// its version, or immediately before it replaces the file, while the second
/// runs: the file left is the one the two leave run one after the other, in
/// one order or the other.
#[test]
fn every_pair_of_overlapping_exports_leaves_a_file_of_one_order() {
    for at in [Step::Chosen, Step::Replacing] {
        for a in KINDS {
            for b in KINDS {
                let orders = [serial(a, b), serial(b, a)];
                let (dir, path) = published();
                let o = overlap_at(at, runs(a, &path), runs(b, &path));
                let left = fs::read(&path).ok();
                assert!(
                    orders.contains(&left),
                    "{a:?} paused at {at:?}, {b:?} run: left {:?}, one after the other {:?} or {:?}",
                    left.as_deref().map(String::from_utf8_lossy),
                    orders[0].as_deref().map(String::from_utf8_lossy),
                    orders[1].as_deref().map(String::from_utf8_lossy),
                );
                assert_eq!(o.a.is_ok(), a != Kind::Refused, "{at:?}: {a:?} then {b:?}: {:?}", o.a);
                assert_eq!(o.b.is_ok(), b != Kind::Refused, "{at:?}: {a:?} then {b:?}: {:?}", o.b);
                assert_eq!(names_in(dir.path()), [NAME], "{at:?}: {a:?} then {b:?}");
            }
        }
    }
}

/// After an export ends, by a write, with nothing to write, refused, refused
/// for want of a version, or because the file kept changing, neither the
/// lock file nor a temporary file is left; a first export into a directory
/// that does not exist makes it and leaves only the description there.
#[test]
fn nothing_is_left_beside_the_description_after_any_ending() {
    let (dir, path) = published();
    run(Kind::Bump { changed: false }, &path, &mut |_| {}).unwrap();
    assert_eq!(names_in(dir.path()), [NAME], "written");
    export_to::<dyn minimal::Sample>(&path, Some("3.0.0")).unwrap();
    assert_eq!(names_in(dir.path()), [NAME], "nothing to write");
    run(Kind::Refused, &path, &mut |_| {}).unwrap_err();
    assert_eq!(names_in(dir.path()), [NAME], "refused");
    let mut n = 0;
    let error = export_watched::<dyn minimal::Sample>(&path, None, &mut |step| {
        if step == Step::Chosen {
            n += 1;
            fs::write(&path, sample(&format!("4.0.{n}"))).unwrap();
        }
    })
    .unwrap_err();
    assert!(matches!(error, ExportError::FileChanging { .. }), "{error:?}");
    assert_eq!(names_in(dir.path()), [NAME], "kept changing");

    let empty = tempfile::tempdir().unwrap();
    let error = export_to::<dyn minimal::Sample>(&empty.path().join(NAME), None).unwrap_err();
    assert!(matches!(error, ExportError::VersionNeeded { .. }), "{error:?}");
    assert!(names_in(empty.path()).is_empty(), "no version");
    // Into a directory that does not exist, refused for want of a version:
    // nothing is made, not even the directory.
    let missing = empty.path().join("new").join("sub").join(NAME);
    let error = export_to::<dyn minimal::Sample>(&missing, None).unwrap_err();
    assert!(matches!(error, ExportError::VersionNeeded { .. }), "{error:?}");
    let error = export_to::<Refused>(&missing, Some("1.0.0")).unwrap_err();
    assert!(matches!(error, ExportError::Unsupported(_)), "{error:?}");
    assert!(names_in(empty.path()).is_empty(), "a refused export into a missing directory");
    let fresh = empty.path().join("new").join("sub");
    export_to::<dyn minimal::Sample>(&fresh.join(NAME), Some("1.0.0")).unwrap();
    assert_eq!(names_in(&fresh), [NAME], "a new directory");
    assert_eq!(fs::read(fresh.join(NAME)).unwrap(), sample("1.0.0"));
}

/// A path whose file name is the lock file's is no description: the export
/// refuses it before doing anything, whether a file is there or not, with a
/// version or without, and leaves what is there as it was.
#[test]
fn a_path_named_as_the_lock_file_is_refused() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join(LOCK);
    let refused = format!(
        "cannot write {}: .caravan-description.lock is the name of the description lock, not of a description; nothing was done",
        path.display()
    );
    for version in [Some("1.0.0"), None] {
        let error = export_to::<dyn minimal::Sample>(&path, version).unwrap_err();
        assert!(matches!(error, ExportError::Io { action: "write", .. }), "{error:?}");
        assert_eq!(error.to_string(), refused, "{version:?}");
        assert!(names_in(dir.path()).is_empty(), "{version:?}");
    }
    fs::write(&path, sample("2.0.0")).unwrap();
    for version in [Some("3.0.0"), None] {
        assert_eq!(export_to::<Changed>(&path, version).unwrap_err().to_string(), refused);
        assert_eq!(fs::read(&path).unwrap(), sample("2.0.0"), "{version:?}");
        assert_eq!(names_in(dir.path()), [LOCK], "{version:?}");
    }
    let missing = dir.path().join("missing").join(LOCK);
    export_to::<dyn minimal::Sample>(&missing, Some("1.0.0")).unwrap_err();
    assert!(!dir.path().join("missing").exists());
}

/// After a replacement, the description's modification time is not earlier
/// than a moment taken immediately before the rename, after its bytes were
/// written: a build that started between the two finds it newer than
/// itself. The export is paused there until the clock has visibly moved on.
#[test]
fn a_replaced_description_is_dated_from_its_rename() {
    for first in [false, true] {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join(NAME);
        if !first {
            fs::write(&path, sample("2.0.0")).unwrap();
        }
        let mut before_rename = None;
        export_watched::<dyn minimal::Sample>(&path, Some("3.0.0"), &mut |step| {
            if step == Step::Replacing {
                let at = std::time::SystemTime::now();
                while std::time::SystemTime::now() < at + Duration::from_millis(50) {
                    std::thread::sleep(Duration::from_millis(10));
                }
                before_rename = Some(at);
            }
        })
        .unwrap();
        let at = before_rename.expect("the export replaced the file");
        let modified = fs::metadata(&path).unwrap().modified().unwrap();
        assert!(modified >= at, "first {first}: modified {modified:?}, before the rename {at:?}");
        assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"));
    }
}

/// The lock file is `.caravan-description.lock` in the directory part of the
/// path as written (`.` when there is none); a path that names no file has
/// none: one that ends in a separator, in `.` or in `..`, or is a root.
#[cfg(unix)]
#[test]
fn the_lock_file_is_beside_the_description_as_its_path_is_written() {
    let lock = |p: &str| lock_file(Path::new(p));
    assert_eq!(lock("x.json"), Some(Path::new(".").join(LOCK)));
    assert_eq!(lock("a/b/x.json"), Some(Path::new("a/b").join(LOCK)));
    assert_eq!(lock("a/../x.json"), Some(Path::new("a/..").join(LOCK)));
    assert_eq!(lock("/x.json"), Some(Path::new("/").join(LOCK)));
    let (dir, path) = published();
    assert_eq!(lock_file(&path), Some(dir.path().join(LOCK)));
    let shown = dir.path().display().to_string();
    for spelling in [
        format!("{shown}/."),
        format!("{shown}/"),
        format!("{shown}/sub/.."),
        format!("{}/", path.display()),
        format!("{}/.", path.display()),
        String::from("/"),
        String::from("."),
        String::from(".."),
        String::from("x/"),
        String::new(),
    ] {
        assert_eq!(lock_file(Path::new(&spelling)), None, "{spelling}");
    }
}

/// The path from the current directory to `path`, through the root.
#[cfg(unix)]
fn relative(path: &Path) -> PathBuf {
    let cwd = std::env::current_dir().unwrap();
    let mut out = PathBuf::new();
    for _ in cwd.components().skip(1) {
        out.push("..");
    }
    out.join(path.strip_prefix("/").unwrap())
}

/// A plain exclusive lock the test holds on `<directory>/.caravan-description.lock`
/// makes an export through any spelling of the path wait, before it reads or
/// changes the description: absolute; relative to the current directory;
/// through `..` after a directory that exists and after one that does not
/// yet; through a symbolic link to the directory; and through `..` after a
/// symbolic link to a subdirectory elsewhere, which the system resolves from
/// where the link points. Through a directory that does not exist yet, the
/// export first decides, unlocked and changing nothing, that it will write,
/// and only then makes the directory and waits.
#[cfg(unix)]
#[test]
fn a_lock_held_beside_the_description_holds_every_spelling_of_its_path() {
    let (dir, path) = published();
    fs::create_dir(dir.path().join("sub")).unwrap();
    let links = tempfile::tempdir().unwrap();
    let link = links.path().join("link");
    std::os::unix::fs::symlink(dir.path(), &link).unwrap();
    // `links/inner` points at `dir/sub`, so `links/inner/..` is `dir`, not
    // `links`.
    let inner = links.path().join("inner");
    std::os::unix::fs::symlink(dir.path().join("sub"), &inner).unwrap();
    let nothere = dir.path().join("nothere");
    let lock = dir.path().join(LOCK);
    let spellings = [
        path.clone(),
        relative(&path),
        dir.path().join("sub").join("..").join(NAME),
        nothere.join("..").join(NAME),
        link.join(NAME),
        inner.join("..").join(NAME),
        relative(&inner.join("..").join(NAME)),
        PathBuf::from(format!("{}//{NAME}", dir.path().display())),
    ];
    for spelling in &spellings {
        fs::write(&path, sample("2.0.0")).unwrap();
        let held = fs::OpenOptions::new()
            .read(true)
            .write(true)
            .create(true)
            .truncate(false)
            .open(&lock)
            .unwrap();
        held.lock().unwrap();
        // Through a directory that does not exist yet, the export decides
        // first, with no lock and changing nothing, that it will write; it
        // then makes the directory and waits for the lock there.
        let deciding_first = !spelling.parent().unwrap().is_dir();
        let (tell, told) = mpsc::channel::<&'static str>();
        let export = std::thread::spawn({
            let spelling = spelling.clone();
            move || {
                let outcome = export_watched::<dyn minimal::Sample>(&spelling, Some("3.0.0"), &mut |step| {
                    match step {
                        Step::Waiting => tell.send("waits").unwrap(),
                        Step::Chosen => tell.send("chose").unwrap(),
                        _ => {}
                    }
                });
                tell.send("done").unwrap();
                outcome
            }
        });
        let shown = spelling.display();
        if deciding_first {
            assert_eq!(told.recv_timeout(NO_ANSWER), Ok("chose"), "{shown}: did not decide first");
        }
        assert_eq!(told.recv_timeout(NO_ANSWER), Ok("waits"), "{shown}: did not wait");
        assert_eq!(told.try_recv(), Err(mpsc::TryRecvError::Empty), "{shown}: went on");
        assert_eq!(fs::read(&path).unwrap(), sample("2.0.0"), "{shown}");
        drop(held);
        assert_eq!(told.recv_timeout(NO_ANSWER), Ok("chose"), "{shown}");
        assert_eq!(told.recv_timeout(NO_ANSWER), Ok("done"), "{shown}");
        assert_eq!(export.join().unwrap().unwrap(), *spelling);
        assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"), "{shown}");
        // Making the lock made the directories the spelling passes through.
        if nothere.exists() {
            fs::remove_dir(&nothere).unwrap();
        }
        assert_eq!(names_in(dir.path()), [NAME, "sub"], "{shown}");
    }
}

/// Something other than a regular file at the lock file's name (a FIFO, a
/// directory): it is not opened, so nothing hangs, and the lock cannot be
/// taken. An export that would replace the file fails, saying so, and
/// changes nothing; one with nothing to write succeeds.
#[cfg(unix)]
#[test]
fn a_lock_name_that_is_no_regular_file_lets_nothing_be_written() {
    for what in ["fifo", "directory"] {
        let (dir, path) = published();
        let lock = dir.path().join(LOCK);
        if what == "fifo" {
            let status = Command::new("mkfifo").arg(&lock).status().expect("mkfifo runs");
            assert!(status.success());
        } else {
            fs::create_dir(&lock).unwrap();
        }
        for kind in [Kind::Bump { changed: false }, Kind::Keep { changed: true }, Kind::Same { changed: true }] {
            let error = run(kind, &path, &mut |_| {}).unwrap_err();
            assert!(matches!(error, ExportError::LockUnavailable { .. }), "{what}: {kind:?}: {error:?}");
            assert_eq!(error.to_string(), no_lock(&path, "not a regular file"), "{what}: {kind:?}");
        }
        for kind in [Kind::Keep { changed: false }, Kind::Same { changed: false }] {
            assert_eq!(run(kind, &path, &mut |_| {}).unwrap(), path, "{what}: {kind:?}");
        }
        assert_eq!(fs::read(&path).unwrap(), sample("2.0.0"), "{what}");
        assert_eq!(names_in(dir.path()), [LOCK, NAME], "{what}");
        assert!(!fs::metadata(&lock).unwrap().is_file(), "{what}: replaced");
    }
}

/// A file with bytes in it at the lock file's name is no lock file: here the
/// description itself, under that name, with the destination a symbolic
/// link to it. An export with nothing to write succeeds; one that would
/// write fails, the lock not taken; both names and the bytes stay.
#[cfg(unix)]
#[test]
fn a_lock_name_holding_bytes_is_no_lock_and_is_not_removed() {
    let dir = tempfile::tempdir().unwrap();
    let lock = dir.path().join(LOCK);
    let path = dir.path().join(NAME);
    fs::write(&lock, sample("2.0.0")).unwrap();
    std::os::unix::fs::symlink(LOCK, &path).unwrap();
    let unchanged = |what: &str| {
        assert_eq!(names_in(dir.path()), [LOCK, NAME], "{what}");
        assert!(fs::symlink_metadata(&path).unwrap().file_type().is_symlink(), "{what}");
        assert_eq!(fs::read(&lock).unwrap(), sample("2.0.0"), "{what}");
    };
    for kind in [Kind::Keep { changed: false }, Kind::Same { changed: false }] {
        assert_eq!(run(kind, &path, &mut |_| {}).unwrap(), path, "{kind:?}");
        unchanged(&format!("{kind:?}"));
    }
    for kind in [Kind::Keep { changed: true }, Kind::Bump { changed: false }] {
        let error = run(kind, &path, &mut |_| {}).unwrap_err();
        assert_eq!(error.to_string(), no_lock(&path, "not an empty file"), "{kind:?}");
        unchanged(&format!("{kind:?}"));
    }
}

/// Only a regular file is read at the destination: a FIFO there is refused
/// without being opened, given a version or not, so nothing waits on it
/// holding the lock; it stays, and the lock file is gone. A directory there
/// is refused in the system's words.
#[cfg(unix)]
#[test]
fn a_destination_that_is_no_regular_file_is_not_read() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join(NAME);
    let status = Command::new("mkfifo").arg(&path).status().expect("mkfifo runs");
    assert!(status.success());
    for version in [None, Some("3.0.0")] {
        let (tell, told) = mpsc::channel();
        let export = std::thread::spawn({
            let path = path.clone();
            move || tell.send(export_to::<dyn minimal::Sample>(&path, version)).unwrap()
        });
        // A thread left waiting on the FIFO ends with the test process.
        let outcome = told
            .recv_timeout(Duration::from_secs(10))
            .unwrap_or_else(|_| panic!("{version:?}: the export opened the FIFO and waited on it"));
        export.join().unwrap();
        let error = outcome.unwrap_err();
        assert_eq!(
            error.to_string(),
            format!("cannot read {}: not a regular file", path.display()),
            "{version:?}"
        );
        assert_eq!(names_in(dir.path()), [NAME], "{version:?}");
        assert!(
            std::os::unix::fs::FileTypeExt::is_fifo(&fs::metadata(&path).unwrap().file_type()),
            "{version:?}"
        );
    }
    let other = tempfile::tempdir().unwrap();
    let path = other.path().join(NAME);
    fs::create_dir(&path).unwrap();
    let error = export_to::<dyn minimal::Sample>(&path, None).unwrap_err();
    assert!(matches!(error, ExportError::Io { action: "read", .. }), "{error:?}");
    let error = export_to::<dyn minimal::Sample>(&path, Some("1.0.0")).unwrap_err();
    assert!(matches!(error, ExportError::Io { action: "write", .. }), "{error:?}");
    assert_eq!(names_in(other.path()), [NAME]);
}

/// A refused export inside the critical section changes nothing and lets the
/// next export go on: one waiting for it, and one after it.
#[test]
fn a_refused_export_releases_the_lock_and_changes_nothing() {
    let (dir, path) = published();
    let o = overlap(runs(Kind::Refused, &path), runs(Kind::Bump { changed: false }, &path));
    assert!(matches!(o.a, Err(ExportError::Unsupported(ref m)) if m.contains("a form a description cannot state")), "{:?}", o.a);
    assert!(o.b_waited);
    assert_eq!(o.b.unwrap(), path);
    assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"));

    fs::write(&path, sample("2.0.0")).unwrap();
    run(Kind::Refused, &path, &mut |_| {}).unwrap_err();
    assert_eq!(fs::read(&path).unwrap(), sample("2.0.0"));
    let mut waited = false;
    run(Kind::Bump { changed: false }, &path, &mut |step| waited |= step == Step::Waiting).unwrap();
    assert!(!waited, "the refused export kept the lock");
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// Two descriptions in one directory share its lock and take turns; two in
/// two directories do not wait for each other.
#[test]
fn descriptions_in_one_directory_take_turns_and_in_two_do_not() {
    let (dir, path) = published();
    let (other_dir, other) = published();
    let beside = dir.path().join("other.interface.json");
    fs::write(&beside, sample("2.0.0")).unwrap();
    for (second, waits) in [(&other, false), (&beside, true)] {
        let o = overlap(runs(Kind::Keep { changed: false }, &path), runs(Kind::Bump { changed: false }, second));
        assert_eq!(o.b_waited, waits, "{} waited for {}: {}", second.display(), path.display(), o.b_waited);
        o.a.unwrap();
        o.b.unwrap();
        assert_eq!(fs::read(second).unwrap(), sample("3.0.0"));
        assert_eq!(fs::read(&path).unwrap(), sample("2.0.0"));
    }
    assert_eq!(names_in(other_dir.path()), [NAME]);
    assert_eq!(names_in(dir.path()), ["other.interface.json", NAME]);
}

/// Many exports of one file at once, each with a version of its own so that
/// each writes: from the choice of its version to the replacement of the
/// file, no two are ever inside at once.
#[test]
fn a_crowd_of_exports_of_one_file_goes_in_one_at_a_time() {
    use std::sync::atomic::{AtomicUsize, Ordering};
    let (dir, path) = published();
    let inside = AtomicUsize::new(0);
    let most = AtomicUsize::new(0);
    std::thread::scope(|s| {
        for i in 0..16 {
            let (path, inside, most) = (&path, &inside, &most);
            s.spawn(move || {
                let version = format!("3.0.{i}");
                let mut entered = false;
                let watch = &mut |step: Step| match step {
                    Step::Chosen if !entered => {
                        entered = true;
                        let now = inside.fetch_add(1, Ordering::SeqCst) + 1;
                        most.fetch_max(now, Ordering::SeqCst);
                        for _ in 0..100 {
                            std::thread::yield_now();
                        }
                    }
                    Step::Replacing => {
                        inside.fetch_sub(1, Ordering::SeqCst);
                    }
                    _ => {}
                };
                if i % 2 == 0 {
                    export_watched::<dyn minimal::Sample>(path, Some(&version), watch).unwrap();
                } else {
                    export_watched::<Changed>(path, Some(&version), watch).unwrap();
                }
            });
        }
    });
    assert_eq!(most.load(Ordering::SeqCst), 1, "two exports were inside at once");
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// A holds the lock; B waits for it; A ends and removes the lock file; B,
/// woken, is paused before it checks that the file it locked is still the
/// lock file, while C makes a new lock file and goes in. B, resumed, finds
/// its file gone and waits for C, and goes in only once C is done.
#[cfg(unix)]
#[test]
fn a_waiter_whose_lock_file_was_removed_does_not_go_in_beside_a_newcomer() {
    let (dir, path) = published();
    let b_bytes = changed("3.0.1");
    let p = path.as_path();
    std::thread::scope(|s| {
        // Made here, so that a failed assertion drops the senders before the
        // scope joins the threads, and a paused thread goes on.
        let (tell, told) = mpsc::channel::<&'static str>();
        let (resume_a, a_resumed) = mpsc::channel::<()>();
        let (resume_b, b_resumed) = mpsc::channel::<()>();
        let (resume_c, c_resumed) = mpsc::channel::<()>();
        let t = tell.clone();
        let a = s.spawn(move || {
            export_watched::<dyn minimal::Sample>(p, Some("3.0.0"), &mut |step| {
                if step == Step::Chosen {
                    t.send("a inside").unwrap();
                    let _ = a_resumed.recv();
                }
            })
        });
        assert_eq!(told.recv_timeout(NO_ANSWER), Ok("a inside"));
        let t = tell.clone();
        let b = s.spawn(move || {
            let mut locked = 0;
            export_watched::<Changed>(p, Some("3.0.1"), &mut |step: Step| match step {
                Step::Waiting => {
                    let _ = t.send("b waits");
                }
                Step::Locked => {
                    locked += 1;
                    if locked == 1 {
                        let _ = t.send("b locked");
                        let _ = b_resumed.recv();
                    }
                }
                Step::Chosen => {
                    let _ = t.send("b inside");
                }
                _ => {}
            })
        });
        assert_eq!(told.recv_timeout(NO_ANSWER), Ok("b waits"));
        resume_a.send(()).unwrap();
        assert_eq!(a.join().unwrap().unwrap(), path);
        assert_eq!(told.recv_timeout(NO_ANSWER), Ok("b locked"));
        assert!(!dir.path().join(LOCK).exists(), "A left the lock file");
        let t = tell.clone();
        let c = s.spawn(move || {
            export_watched::<dyn minimal::Sample>(p, Some("3.0.2"), &mut |step| {
                if step == Step::Chosen {
                    let _ = t.send("c inside");
                    let _ = c_resumed.recv();
                }
            })
        });
        assert_eq!(told.recv_timeout(NO_ANSWER), Ok("c inside"));
        resume_b.send(()).unwrap();
        let next = told.recv_timeout(NO_ANSWER);
        resume_c.send(()).unwrap();
        assert_eq!(next, Ok("b waits"), "B went in beside C");
        assert_eq!(c.join().unwrap().unwrap(), path);
        assert_eq!(told.recv_timeout(NO_ANSWER), Ok("b inside"));
        assert_eq!(b.join().unwrap().unwrap(), path);
    });
    assert_eq!(fs::read(&path).unwrap(), b_bytes, "B did not run last");
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// An export keeps the permission bits of the file it replaces, given no
/// version and given one; a first export gives the new file the process's
/// default, the mode a plain write of a new file gets.
#[cfg(unix)]
#[test]
fn an_export_keeps_the_permission_bits_of_the_file_it_replaces() {
    use std::os::unix::fs::PermissionsExt as _;
    let mode = |path: &Path| fs::metadata(path).unwrap().permissions().mode() & 0o777;
    for bits in [0o600, 0o640, 0o664, 0o755] {
        let (dir, path) = published();
        fs::set_permissions(&path, fs::Permissions::from_mode(bits)).unwrap();
        // Changed code, so that the export given no version writes.
        run(Kind::Keep { changed: true }, &path, &mut |_| {}).unwrap();
        assert_ne!(fs::read(&path).unwrap(), sample("2.0.0"), "{bits:o}: nothing was written");
        assert_eq!(mode(&path), bits, "{bits:o}, no version");
        run(Kind::Bump { changed: false }, &path, &mut |_| {}).unwrap();
        assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"));
        assert_eq!(mode(&path), bits, "{bits:o}, a version");
        assert_eq!(names_in(dir.path()), [NAME]);
    }
    let dir = tempfile::tempdir().unwrap();
    let plain = dir.path().join("plain");
    fs::write(&plain, b"x").unwrap();
    let path = dir.path().join(NAME);
    export_to::<dyn minimal::Sample>(&path, Some("1.0.0")).unwrap();
    assert_eq!(mode(&path), mode(&plain), "a first export");
}

// ---------------------------------------------------------------------------
// In processes
// ---------------------------------------------------------------------------

/// The body of each process of the tests below; a no-op when run on its own.
/// `keep` exports with no version and, once it has chosen it, waits for a
/// line on its input; `replace` exports changed code with no version and
/// waits so immediately before it replaces the file; `bump` exports 3.0.0
/// and says when it waits for the lock; `first` exports 1.0.0 and waits once
/// it holds the lock; `first-changed` exports changed code at 1.0.0 and says
/// when it waits for the lock; `tell` exports 3.0.0; `filled` exports
/// changed code at 3.0.0 and says the mode of its temporary file immediately
/// before the file is given its bytes; `cases` runs exports with nothing to write and
/// exports that would write, and says how each ended; `hold` takes a plain
/// exclusive lock on the file at the path and keeps it until a line comes on
/// its input.
#[test]
fn an_overlapping_export_process() {
    let Some(path) = std::env::var_os("CARAVAN_OVERLAP_PATH") else {
        return;
    };
    let path = PathBuf::from(path);
    let role = std::env::var("CARAVAN_OVERLAP_ROLE").unwrap();
    let wait_for_a_line = || {
        let mut line = String::new();
        std::io::stdin().read_line(&mut line).unwrap();
    };
    if role == "hold" {
        let file = fs::OpenOptions::new()
            .read(true)
            .write(true)
            .create(true)
            .truncate(false)
            .open(&path)
            .unwrap();
        file.lock().unwrap();
        println!("overlap: locked");
        wait_for_a_line();
        return;
    }
    if role == "cases" {
        // The file's own code first: nothing to write, given no version or
        // the file's version.
        for (case, version) in [("same-none", None), ("same-version", Some("2.0.0"))] {
            match export_to::<dyn minimal::Sample>(&path, version) {
                Ok(_) => println!("overlap: {case} ok"),
                Err(e) => println!("overlap: {case} {e}"),
            }
        }
        // Changed code, so that each export would write if it went on.
        for (case, version) in [("none", None), ("version", Some("3.0.0"))] {
            match export_to::<Changed>(&path, version) {
                Ok(_) => println!("overlap: {case} wrote"),
                Err(e) => println!("overlap: {case} {e}"),
            }
        }
        return;
    }
    let mut paused = false;
    let outcome = match role.as_str() {
        "tell" => export_to::<dyn minimal::Sample>(&path, Some("3.0.0")),
        "keep" => export_watched::<dyn minimal::Sample>(&path, None, &mut |step| {
            if step == Step::Chosen && !paused {
                paused = true;
                println!("overlap: chosen");
                wait_for_a_line();
            }
        }),
        "replace" => export_watched::<Changed>(&path, None, &mut |step| {
            if step == Step::Replacing && !paused {
                paused = true;
                println!("overlap: replacing");
                wait_for_a_line();
            }
        }),
        "bump" => export_watched::<dyn minimal::Sample>(&path, Some("3.0.0"), &mut |step| {
            if step == Step::Waiting {
                println!("overlap: waiting");
            }
        }),
        "first" => export_watched::<dyn minimal::Sample>(&path, Some("1.0.0"), &mut |step| {
            if step == Step::Locked && !paused {
                paused = true;
                println!("overlap: locked");
                wait_for_a_line();
            }
        }),
        "first-changed" => export_watched::<Changed>(&path, Some("1.0.0"), &mut |step| {
            if step == Step::Waiting {
                println!("overlap: waiting");
            }
        }),
        #[cfg(unix)]
        "filled" => export_watched::<Changed>(&path, Some("3.0.0"), &mut |step| {
            use std::os::unix::fs::PermissionsExt as _;
            if step == Step::Filling {
                for entry in fs::read_dir(path.parent().unwrap()).unwrap() {
                    let entry = entry.unwrap();
                    if entry.file_name().to_string_lossy().starts_with(".caravan-export.") {
                        let mode = entry.metadata().unwrap().permissions().mode() & 0o777;
                        println!("overlap: filled {mode:o}");
                    }
                }
            }
        }),
        other => panic!("no role {other}"),
    };
    println!("overlap: done {}", if outcome.is_ok() { "ok" } else { "refused" });
    outcome.unwrap();
}

/// A process of the test binary that runs `role` on `path`.
fn command(role: &str, path: &Path) -> Command {
    let mut command = Command::new(std::env::current_exe().unwrap());
    command
        .args(["an_overlapping_export_process", "--exact", "--nocapture", "--test-threads", "1"])
        .env("CARAVAN_OVERLAP_ROLE", role)
        .env("CARAVAN_OVERLAP_PATH", path);
    command
}

fn process(role: &str, path: &Path) -> Child {
    command(role, path).stdin(Stdio::piped()).stdout(Stdio::piped()).spawn().unwrap()
}

/// The first line of `lines` that holds one of `marks`, from the mark on, or
/// `"eof"`. The test harness may print its own text before a mark, on the
/// same line.
fn until(lines: &mut impl Iterator<Item = std::io::Result<String>>, marks: &[&str]) -> String {
    for line in lines {
        let line = line.unwrap();
        if let Some(at) = marks.iter().filter_map(|m| line.find(m)).min() {
            return line[at..].to_string();
        }
    }
    String::from("eof")
}

/// The case first reported, in two processes.
#[test]
fn a_bump_by_another_process_during_an_export_that_keeps_the_version_survives() {
    let (dir, path) = published();
    let mut keep = process("keep", &path);
    let mut keep_out = BufReader::new(keep.stdout.take().unwrap()).lines();
    assert_eq!(until(&mut keep_out, &["overlap: chosen"]), "overlap: chosen");
    let mut bump = process("bump", &path);
    let mut bump_out = BufReader::new(bump.stdout.take().unwrap()).lines();
    let first = until(&mut bump_out, &["overlap: waiting", "overlap: done"]);
    writeln!(keep.stdin.take().unwrap(), "go").unwrap();
    if first == "overlap: waiting" {
        assert_eq!(until(&mut bump_out, &["overlap: done"]), "overlap: done ok");
    }
    assert_eq!(until(&mut keep_out, &["overlap: done"]), "overlap: done ok");
    assert!(keep.wait().unwrap().success());
    assert!(bump.wait().unwrap().success());
    assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"), "the bump was undone");
    assert_eq!(first, "overlap: waiting", "the bump did not wait for the destination's lock");
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// Two first exports into one directory that does not exist, in two
/// processes: the first makes the directory and is paused once it holds the
/// lock there; the second finds the lock held and waits. The file left is
/// the one the two leave one after the other, and nothing else is there.
/// (No export can keep a version here: there is no file to keep it from.)
#[test]
fn two_first_exports_into_one_missing_directory_run_one_after_the_other() {
    let root = tempfile::tempdir().unwrap();
    let dir = root.path().join("new").join("sub");
    let path = dir.join(NAME);
    let mut first = process("first", &path);
    let mut first_out = BufReader::new(first.stdout.take().unwrap()).lines();
    assert_eq!(until(&mut first_out, &["overlap: locked", "overlap: done"]), "overlap: locked");
    let mut second = process("first-changed", &path);
    let mut second_out = BufReader::new(second.stdout.take().unwrap()).lines();
    let waited = until(&mut second_out, &["overlap: waiting", "overlap: done"]);
    writeln!(first.stdin.take().unwrap(), "go").unwrap();
    assert_eq!(until(&mut first_out, &["overlap: done"]), "overlap: done ok");
    if waited == "overlap: waiting" {
        assert_eq!(until(&mut second_out, &["overlap: done"]), "overlap: done ok");
    }
    assert!(first.wait().unwrap().success());
    assert!(second.wait().unwrap().success());
    assert_eq!(waited, "overlap: waiting", "the second export did not wait");
    assert_eq!(fs::read(&path).unwrap(), changed("1.0.0"), "not the file of the two one after the other");
    assert_eq!(names_in(&dir), [NAME]);
}

/// Nothing in the environment matters: an export paused immediately before
/// it replaces the file and a bump, in two processes whose `TMPDIR` differ
/// (one of them a directory that does not exist, or unset), or are the same
/// directory that does not exist, exclude each other. The bump waits, and
/// its version stands.
#[cfg(unix)]
#[test]
fn exports_whose_environments_differ_exclude_each_other() {
    let tmp = tempfile::tempdir().unwrap();
    let missing = tmp.path().join("missing");
    let also_missing = tmp.path().join("also-missing");
    let cases: [(Option<&Path>, Option<&Path>); 3] = [
        (Some(&missing), Some(tmp.path())),
        // Both under one lock directory that does not exist.
        (Some(&missing), Some(&missing)),
        (None, Some(&also_missing)),
    ];
    for (keeper_tmpdir, bump_tmpdir) in cases {
        let (dir, path) = published();
        let spawn = |role: &str, tmpdir: Option<&Path>| {
            let mut command = command(role, &path);
            match tmpdir {
                Some(value) => command.env("TMPDIR", value),
                None => command.env_remove("TMPDIR"),
            };
            command.stdin(Stdio::piped()).stdout(Stdio::piped()).spawn().unwrap()
        };
        let case = format!("{keeper_tmpdir:?} and {bump_tmpdir:?}");
        let mut keeper = spawn("replace", keeper_tmpdir);
        let mut keeper_out = BufReader::new(keeper.stdout.take().unwrap()).lines();
        assert_eq!(
            until(&mut keeper_out, &["overlap: replacing", "overlap: done"]),
            "overlap: replacing",
            "{case}"
        );
        let mut bump = spawn("bump", bump_tmpdir);
        let mut bump_out = BufReader::new(bump.stdout.take().unwrap()).lines();
        let first = until(&mut bump_out, &["overlap: waiting", "overlap: done"]);
        writeln!(keeper.stdin.take().unwrap(), "go").unwrap();
        assert_eq!(until(&mut keeper_out, &["overlap: done"]), "overlap: done ok", "{case}");
        if first == "overlap: waiting" {
            assert_eq!(until(&mut bump_out, &["overlap: done"]), "overlap: done ok", "{case}");
        }
        assert!(keeper.wait().unwrap().success(), "{case}");
        assert!(bump.wait().unwrap().success(), "{case}");
        assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"), "{case}: the bump was undone");
        assert_eq!(first, "overlap: waiting", "{case}: the bump did not wait");
        assert_eq!(names_in(dir.path()), [NAME], "{case}");
    }
    assert!(!missing.exists());
    assert!(!also_missing.exists());
}

/// A process killed while it holds the lock leaves the lock file, unlocked:
/// the next export does not wait, succeeds, and removes it.
#[test]
fn a_process_that_dies_holding_the_lock_does_not_block_the_next_export() {
    let (dir, path) = published();
    let mut keep = process("keep", &path);
    let mut keep_out = BufReader::new(keep.stdout.take().unwrap()).lines();
    assert_eq!(until(&mut keep_out, &["overlap: chosen"]), "overlap: chosen");
    keep.kill().unwrap();
    keep.wait().unwrap();
    drop(keep_out);
    assert_eq!(names_in(dir.path()), [LOCK, NAME], "the killed export removed the lock file");

    let (tell, told) = mpsc::channel();
    std::thread::spawn({
        let path = path.clone();
        move || {
            let mut waited = false;
            let outcome = export_watched::<dyn minimal::Sample>(&path, Some("3.0.0"), &mut |step| {
                waited |= step == Step::Waiting;
            });
            tell.send((outcome, waited)).unwrap();
        }
    });
    let (outcome, waited) = told.recv_timeout(NO_ANSWER).expect("the next export finishes");
    assert_eq!(outcome.unwrap(), path);
    assert!(!waited, "the next export waited for a lock no live process holds");
    assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"));
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// Another process holds a plain exclusive lock on the lock file beside the
/// description: an export waits, and reads the file only once the lock is
/// released. The file is replaced while it waits, and the export keeps the
/// version it then finds, read once.
#[cfg(unix)]
#[test]
fn an_export_waits_for_the_lock_another_process_holds_before_reading_the_file() {
    let (dir, path) = published();
    let lock = dir.path().join(LOCK);
    let mut hold = process("hold", &lock);
    let mut hold_out = BufReader::new(hold.stdout.take().unwrap()).lines();
    assert_eq!(until(&mut hold_out, &["overlap: locked"]), "overlap: locked");

    let (tell, told) = mpsc::channel::<&'static str>();
    let export = std::thread::spawn({
        let path = path.clone();
        move || {
            let outcome = export_watched::<dyn minimal::Sample>(&path, None, &mut |step| {
                match step {
                    Step::Waiting => tell.send("waits").unwrap(),
                    Step::Chosen => tell.send("chose").unwrap(),
                    _ => {}
                }
            });
            tell.send("done").unwrap();
            outcome
        }
    });
    assert_eq!(told.recv_timeout(NO_ANSWER).unwrap(), "waits", "the export did not wait for the lock");
    fs::write(&path, sample("3.0.0")).unwrap();
    assert_eq!(told.try_recv(), Err(mpsc::TryRecvError::Empty), "the export went on under the lock");
    assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"));

    writeln!(hold.stdin.take().unwrap(), "go").unwrap();
    assert!(hold.wait().unwrap().success());
    assert_eq!(told.recv_timeout(NO_ANSWER).unwrap(), "chose");
    assert_eq!(told.recv_timeout(NO_ANSWER).unwrap(), "done", "the export read the file twice");
    assert_eq!(export.join().unwrap().unwrap(), path);
    assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"));
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// An export paused immediately before it replaces the file, after its
/// second read, holds the lock: a bump by another process waits, and the
/// bump's version stands.
#[test]
fn a_bump_by_another_process_waits_for_an_export_about_to_replace_the_file() {
    let (dir, path) = published();
    let (tell, told) = mpsc::channel::<()>();
    let (resume, resumed) = mpsc::channel::<()>();
    let keeper = std::thread::spawn({
        let path = path.clone();
        move || {
            // Changed code, so that the keeper writes: its bytes are not
            // already there.
            export_watched::<Changed>(&path, None, &mut |step| {
                if step == Step::Replacing {
                    tell.send(()).unwrap();
                    resumed.recv().unwrap();
                }
            })
        }
    });
    told.recv_timeout(NO_ANSWER).expect("the keeper reaches the replacement");
    let mut bump = process("bump", &path);
    let mut bump_out = BufReader::new(bump.stdout.take().unwrap()).lines();
    let first = until(&mut bump_out, &["overlap: waiting", "overlap: done"]);
    resume.send(()).unwrap();
    assert_eq!(keeper.join().unwrap().unwrap(), path);
    if first == "overlap: waiting" {
        assert_eq!(until(&mut bump_out, &["overlap: done"]), "overlap: done ok");
    }
    assert!(bump.wait().unwrap().success());
    assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"), "the bump was undone");
    assert_eq!(first, "overlap: waiting", "the bump did not wait for the export about to replace the file");
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// An export (the entry an author's example calls) that finds the lock held
/// by another process says so once, on standard error, naming the lock file,
/// and waits; released, it completes, and says nothing more.
#[cfg(unix)]
#[test]
fn an_export_says_once_on_standard_error_that_it_waits_for_the_lock() {
    let (dir, path) = published();
    let lock = dir.path().join(LOCK);
    let mut hold = process("hold", &lock);
    let mut hold_out = BufReader::new(hold.stdout.take().unwrap()).lines();
    assert_eq!(until(&mut hold_out, &["overlap: locked"]), "overlap: locked");

    let mut tell = command("tell", &path)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .unwrap();
    let (said, heard) = mpsc::channel::<String>();
    let stderr = BufReader::new(tell.stderr.take().unwrap());
    let reader = std::thread::spawn(move || {
        for line in stderr.lines() {
            said.send(line.unwrap()).unwrap();
        }
    });
    let line = heard.recv_timeout(NO_ANSWER).expect("the export says it waits");
    assert_eq!(
        line,
        format!(
            "{}: another process holds this description lock; waiting until it is released",
            lock.display()
        )
    );
    assert_eq!(fs::read(&path).unwrap(), sample("2.0.0"), "the export went on under the lock");

    writeln!(hold.stdin.take().unwrap(), "go").unwrap();
    assert!(hold.wait().unwrap().success());
    assert!(tell.wait().unwrap().success());
    reader.join().unwrap();
    let rest: Vec<String> = heard.try_iter().collect();
    assert!(
        rest.iter().all(|l| !l.contains("another process holds")),
        "said more than once: {rest:?}"
    );
    assert_eq!(fs::read(&path).unwrap(), sample("3.0.0"));
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// The temporary file holds the description's bytes, from the moment it
/// first holds any, with no broader permissions than the description it
/// replaces: under the mask 022, the mode of the temporary file immediately
/// before its bytes are written, with nothing done to it in between, is the
/// description's (0600, 0640); for a new description it is the process's
/// default, its final mode.
#[cfg(unix)]
#[test]
fn the_temporary_file_has_the_descriptions_mode_before_it_holds_its_bytes() {
    use std::os::unix::fs::PermissionsExt as _;
    for bits in [Some(0o600), Some(0o640), None] {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join(NAME);
        if let Some(bits) = bits {
            fs::write(&path, sample("2.0.0")).unwrap();
            fs::set_permissions(&path, fs::Permissions::from_mode(bits)).unwrap();
        }
        let out = Command::new("sh")
            .args(["-c", "umask 022; exec \"$0\" \"$@\""])
            .arg(std::env::current_exe().unwrap())
            .args(["an_overlapping_export_process", "--exact", "--nocapture", "--test-threads", "1"])
            .env("CARAVAN_OVERLAP_ROLE", "filled")
            .env("CARAVAN_OVERLAP_PATH", &path)
            .stdin(Stdio::null())
            .output()
            .expect("the export runs under sh");
        let stdout = String::from_utf8_lossy(&out.stdout).into_owned();
        assert!(out.status.success(), "{bits:?}: {stdout}\n{}", String::from_utf8_lossy(&out.stderr));
        let mut lines = stdout.lines().map(|l| Ok::<String, std::io::Error>(l.to_string()));
        let want = bits.unwrap_or(0o644);
        assert_eq!(until(&mut lines, &["overlap: filled "]), format!("overlap: filled {want:o}"), "{bits:?}");
        assert_eq!(fs::metadata(&path).unwrap().permissions().mode() & 0o777, want, "{bits:?}");
        assert_eq!(fs::read(&path).unwrap(), changed("3.0.0"), "{bits:?}");
        assert_eq!(names_in(dir.path()), [NAME], "{bits:?}");
    }
}

/// The `cases` role run on `path`, as the user `nobody` (65534) through
/// `setpriv` when this process is root, since root may open any file; its
/// standard output.
#[cfg(unix)]
fn cases_as_nobody(path: &Path) -> String {
    use std::os::unix::fs::MetadataExt as _;
    let as_root = fs::metadata(path.parent().unwrap()).unwrap().uid() == 0;
    let mut command = if as_root {
        let mut command = Command::new("setpriv");
        command
            .args(["--reuid=65534", "--regid=65534", "--clear-groups"])
            .arg(std::env::current_exe().unwrap());
        command
    } else {
        Command::new(std::env::current_exe().unwrap())
    };
    let out = command
        .args(["an_overlapping_export_process", "--exact", "--nocapture", "--test-threads", "1"])
        .env("CARAVAN_OVERLAP_ROLE", "cases")
        .env("CARAVAN_OVERLAP_PATH", path)
        .stdin(Stdio::null())
        .output()
        .expect("the export runs (as root, through setpriv)");
    let stdout = String::from_utf8_lossy(&out.stdout).into_owned();
    assert!(out.status.success(), "{stdout}\n{}", String::from_utf8_lossy(&out.stderr));
    stdout
}

/// Each case of the `cases` role ended as expected: the two with nothing to
/// write succeeded, and the two that would write ended with `refused`.
#[cfg(unix)]
fn assert_cases(stdout: &str, refused: &str, what: &str) {
    for case in ["same-none", "same-version"] {
        assert!(stdout.contains(&format!("overlap: {case} ok")), "{what}: {case}: {stdout}");
    }
    for case in ["none", "version"] {
        assert!(stdout.contains(&format!("overlap: {case} {refused}")), "{what}: {case}: {stdout}");
    }
}

/// A description this process may not write (mode 0444) is not replaced,
/// although a rename over it would succeed: an export that would change its
/// bytes, given no version or a version, fails with the system's error, as a
/// write error, and changes nothing. An export with nothing to write (the
/// file already holds its bytes) succeeds without asking, and writes
/// nothing.
#[cfg(unix)]
#[test]
fn a_description_this_process_may_not_write_is_not_replaced() {
    use std::os::unix::fs::PermissionsExt as _;
    let (dir, path) = published();
    fs::set_permissions(dir.path(), fs::Permissions::from_mode(0o777)).unwrap();
    fs::set_permissions(&path, fs::Permissions::from_mode(0o444)).unwrap();
    let stdout = cases_as_nobody(&path);
    let refused = format!("cannot write {}: Permission denied (os error 13)", path.display());
    assert_cases(&stdout, &refused, "read-only");
    assert_eq!(fs::read(&path).unwrap(), sample("2.0.0"));
    assert_eq!(fs::metadata(&path).unwrap().permissions().mode() & 0o777, 0o444);
    assert_eq!(names_in(dir.path()), [NAME]);
}

/// The lock cannot be taken, for a reason the system gives: a lock file the
/// process may not open, or a directory it may not write, where no lock file
/// can be made (nor a temporary file: the message is the lock's). An export
/// that would replace the description fails, naming the lock file and the
/// reason, and changes nothing; one with nothing to write succeeds.
#[cfg(unix)]
#[test]
fn a_lock_this_process_cannot_take_lets_nothing_be_written() {
    use std::os::unix::fs::PermissionsExt as _;
    let denied = "Permission denied (os error 13)";

    let (dir, path) = published();
    let lock = dir.path().join(LOCK);
    fs::write(&lock, b"").unwrap();
    fs::set_permissions(&lock, fs::Permissions::from_mode(0o000)).unwrap();
    fs::set_permissions(dir.path(), fs::Permissions::from_mode(0o777)).unwrap();
    let stdout = cases_as_nobody(&path);
    assert_cases(&stdout, &no_lock(&path, denied), "a lock file it may not open");
    assert_eq!(fs::read(&path).unwrap(), sample("2.0.0"));
    assert_eq!(names_in(dir.path()), [LOCK, NAME]);

    let (dir, path) = published();
    fs::set_permissions(&path, fs::Permissions::from_mode(0o666)).unwrap();
    fs::set_permissions(dir.path(), fs::Permissions::from_mode(0o555)).unwrap();
    let stdout = cases_as_nobody(&path);
    fs::set_permissions(dir.path(), fs::Permissions::from_mode(0o700)).unwrap();
    assert_cases(&stdout, &no_lock(&path, denied), "a directory it may not write");
    assert_eq!(fs::read(&path).unwrap(), sample("2.0.0"));
    assert_eq!(names_in(dir.path()), [NAME]);
}
