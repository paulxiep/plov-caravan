//! The stack that reading and writing an author's value takes.
//!
//! serde calls itself once per array or object open, and what one costs grows
//! with the author's type: every field of a struct has its place on the stack,
//! and so does every struct or array it holds without a `Box` or a `Vec`. The
//! caller's stack may be a thread's 2 MiB, most of it used. So the codec makes
//! one promise, however little stack the caller has beyond what the value itself
//! takes to hand over: a level may cost up to [`LEVEL`].

use std::panic::{AssertUnwindSafe, catch_unwind, resume_unwind};

use super::MAX_DEPTH;

/// What one array or object of a value, with what it holds directly, may take.
const LEVEL: usize = 256 * 1024;

/// What the calls around the levels of a read take: they hand the whole value
/// over, and for the largest inline types need as much as 1.4 levels.
const AROUND: usize = 384 * 1024;

/// Where the system does not say how much stack is left (WASM is one such
/// target), a value is taken to fit with this many levels.
const LEVELS_TAKEN_TO_FIT: usize = 3;

/// There a new stack is also memory the program keeps, all of it, so writing,
/// which cannot know how deep it will go, first gets one for this many levels.
const LEVELS_TO_START_WITH: usize = 8;

/// What writing looks for before each level: the level, and the calls that move
/// the next one to a new stack. What they hand back is small.
const ROOM_FOR_A_LEVEL: usize = LEVEL + 64 * 1024;

/// With less than this left, writing starts on a stack of its own. Much more
/// than nearly every value takes, so that where the stack of a write does end
/// on the way down, which costs a new one for each value held there, is rare.
const ROOM_TO_START_WRITING: usize = 1024 * 1024;

const fn stack_of(levels: usize) -> usize {
    levels * LEVEL + AROUND
}

/// Read a value that nests `depth` deep with `read`, on a stack that has room
/// for it. `Err` says that there is no memory for a new one.
pub(crate) fn reading<T>(depth: usize, read: impl FnOnce() -> T) -> Result<T, String> {
    let fits = match stacker::remaining_stack() {
        _ if depth == 0 => true,
        Some(left) => left >= stack_of(depth),
        None => depth <= LEVELS_TAKEN_TO_FIT,
    };
    match fits {
        true => Ok(read()),
        false => on_new_stack(stack_of(depth), read).map_err(|_| no_memory(stack_of(depth))),
    }
}

/// Write a whole value with `write`, which passes what each array and object
/// holds to [`writing`]. Without memory for a new stack it starts on the
/// caller's, which may do.
pub(crate) fn start_writing<T>(write: impl FnOnce() -> T) -> T {
    match stacker::remaining_stack() {
        Some(left) if left < ROOM_TO_START_WRITING => {
            on_new_stack(stack_of(MAX_DEPTH), write).unwrap_or_else(|write| write())
        }
        _ => write(),
    }
}

/// Write with `write` what an array or object holds, `open` of them being open.
///
/// How deep a value goes is known only by writing it, and writing it twice is
/// not the same to an author: a `Serialize` may count its calls, or hand out an
/// iterator it has only once. So the room for one more level is looked for at
/// each, and the rest of the value goes on elsewhere when there is none.
pub(crate) fn writing<T>(open: usize, write: impl FnOnce() -> T) -> Result<T, String> {
    let (fits, levels) = match stacker::remaining_stack() {
        Some(left) => (left >= ROOM_FOR_A_LEVEL, MAX_DEPTH),
        None => (open <= LEVELS_TAKEN_TO_FIT, LEVELS_TO_START_WITH),
    };
    match fits {
        true => Ok(write()),
        false => on_new_stack(stack_of(levels), write).map_err(|_| no_memory(stack_of(levels))),
    }
}

/// Run `f` on a new stack of `size`, on this thread: thread-locals, the
/// runtime's context and panics are as without it, and nothing has to be
/// `Send`. The operating system backs only the pages used. `Err` gives `f`
/// back, not run: there is no memory for the stack.
fn on_new_stack<T, F: FnOnce() -> T>(size: usize, f: F) -> Result<T, F> {
    let mut waiting = Some(f);
    let run = AssertUnwindSafe(|| stacker::grow(size, || waiting.take().map(|f| f())));
    let ended = catch_unwind(run);
    match (ended, waiting) {
        (Ok(Some(value)), _) => Ok(value),
        // `stacker` panics when the system refuses the memory.
        (_, Some(f)) => Err(f),
        // A panic of the author's code goes on as it was.
        (Err(payload), None) => resume_unwind(payload),
        (Ok(None), None) => unreachable!("`f` was there to run"),
    }
}

/// Whether writing the text of a `serde_json::Value`, whose levels take a few
/// KiB each, can go one level further. It can, unless [`start_writing`] had to
/// do without a new stack.
pub(crate) fn room_for_text() -> Result<(), String> {
    match stacker::remaining_stack() {
        Some(left) if left < 64 * 1024 => Err(no_memory(stack_of(MAX_DEPTH))),
        _ => Ok(()),
    }
}

fn no_memory(size: usize) -> String {
    format!("no memory for a stack of {size} bytes")
}
