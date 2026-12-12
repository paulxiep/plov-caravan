# describe

`describe` checks, formats and digests Caravan interface descriptions, the files defined by [the interface description format](../../wire/interface.md). It is for authors and implementers who have no Caravan SDK at hand: a description written by hand, or produced by another tool, can be checked against the same rules the SDKs apply, put into its exact byte form, and given its digest.

## Running it

From a checkout, with Go installed:

```sh
cd conformance/describe
go run . check ../wire/testdata/canonical/accept/minimal.interface.json
go run . digest ../wire/testdata/canonical/accept/minimal.interface.json
go run . format ../wire/testdata/canonical/reject/indent-tabs.json
```

`check` prints the interface's identity and its digest:

```text
Sample@1.0.0 sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc
```

To put a file into its exact byte form in place:

```sh
cp ../wire/testdata/canonical/reject/indent-tabs.json /tmp/tabs.interface.json
go run . format --write /tmp/tabs.interface.json
go run . check /tmp/tabs.interface.json
```

To build a binary instead: `go build -o describe .` (from `conformance/describe`).

## Commands

| Command | What it does |
|---|---|
| `describe check <file>` | Reads the file. If it is accepted, prints `<Interface>@<version> <digest>`; if not, prints the first diagnostic. |
| `describe digest <file>` | Prints the digest of an accepted file. |
| `describe format <file>` | Prints the file in its exact byte form, if it has one: a file whose only faults are in its byte form (a byte-order mark, CRLF line endings, indentation, key order and the like) is formatted; a file with any other fault is refused with its diagnostic. |
| `describe format --write <file>` | The same, written over the file instead of printed. A file already in its exact form is left untouched. This command takes the description lock (below). |

A diagnostic is printed on standard error as `<file>:<line>:<column>: <rule>: <message> (expected "<text>")`.

## Exit status

| Status | Meaning |
|---|---|
| `0` | Done: the file is accepted (`check`, `digest`), or its exact form was printed or written (`format`). |
| `1` | The file is refused; the diagnostic is on standard error. |
| `2` | A usage error, a file that cannot be read or written, output that cannot be written, or (`format --write`) a file that kept changing while it was read or a description lock that could not be taken, in which case nothing was written. |

`go run` prints `exit status <n>` for a non-zero status and then exits with status `1` whatever `<n>` was; a script that needs to tell `1` from `2` runs the built binary.

## The description lock

### Which commands take it

Every command of the Caravan tools that writes a description file takes the description lock:

- the Rust SDK's export (`caravan_rpc::export`, run by an export build),
- the Python SDK's `python -m caravan_rpc.describe export` and `python -m caravan_rpc.describe format --write`,
- the Python SDK's `python -m caravan_rpc.describe generate`, which writes the caller and a copy of the description into its `--out` directory. It does not copy a description onto itself, and it refuses to put an older version, another interface's description, or anything at all over a file whose version it cannot read, in place of a description already in `--out`. The caller and the copy only work together, so `generate` reads the description once (bytes, permission bits and identity from one open file, a regular file wherever it is), decides every refusal and prepares both files before it renames either: when one of the two cannot be written, neither is, and the pair that was there still works. It renames the copy first; if the caller's rename then fails, or the command is interrupted before it, what was at the copy's name is put back: the same file or symbolic link, or, where the file system makes no hard links, a new one with its bytes and permission bits or its target. A regenerated caller module gets a modification time at least a whole second later than the one it replaces, and a generated caller always runs its declarations from its source file, so a process started afterwards runs the new caller (a caller generated before callers had that first statement is refused until the one-time step the Python SDK's README describes). A `generate` that is killed between its two renames leaves the new copy beside the old module: with one description file name for every version the old caller refuses to connect (`description-mismatch`); with a file name per version it goes on working at its old version; running `generate` again finishes either,
- this command's `describe format --write`.

A command that writes a description refuses a path that leads to something other than a regular file (a FIFO, a socket, a device), without opening it, and changes nothing; `describe format --write` exits with status `2` and prints `describe: cannot read <file>: not a regular file`. The commands that only read (`check`, `digest`, `format` without `--write`) read whatever the path gives, a pipe included.

A description cannot be named `.caravan-description.lock`: that is the lock file's name, and `describe format --write` refuses such a path before doing anything (the commands that only read may still read it).

An export given a version publishes that version. An export given no version, and a formatter, keep the version the file states. If a command keeping the version overlapped with one publishing a new version, the first could write the old version back after the second had published. The lock prevents this. The commands that only read a description (`check`, `digest`, `format` without `--write`, an ordinary build) take no lock.

### Where it is

The lock file is `.caravan-description.lock` in the description's own directory: the directory part of the path exactly as the command was given it (`.` when there is none), joined with that name. It is opened as written; the system resolves links and `..` itself, so every spelling of one directory reaches one lock file. There is one lock per directory: commands on two descriptions in one directory take turns.

A lock file is an empty regular file, and no command ever writes to it. A file with bytes in it at that name is not taken for the lock (the lock cannot be taken, with the reason "not an empty file") and is never removed. So a description reached through a symbolic link to a file named `.caravan-description.lock` in its directory, or a file whose name differs from the lock's only in letter case on a file system that ignores case, is never opened as the lock or removed with it.

The lock is beside the file so that whoever can replace the description can take it: by any spelling of the path, and whatever the environment variables, user or container of the command. Nothing about the lock depends on environment variables or on agreement between the tools beyond the file's name.

### Taking it

A command takes the lock before its first read of the description and holds it until the description has been replaced, or until it has decided to write nothing.

1. If the description's directory does not exist, there is no lock yet and no file. A command creates the directory only when it is going to write into it (an export does; a command that refuses creates nothing); it then takes the lock there and reads again under the lock, since another command may have written meanwhile. No command removes a directory.
2. It looks at what the lock file's name leads to, following links. Only a regular file is a lock file: if something else is there (a directory, a FIFO, a socket, a device), it is not opened and the lock cannot be taken. If nothing is there, the lock file is created, with permissions `0666` before the process's umask. If the lock file cannot be opened for reading and writing for lack of permission, it is opened for reading only.
3. On Unix the lock is an exclusive `flock` on the open lock file (not an `fcntl` or `lockf` record lock, which on Linux does not exclude a `flock` holder). On Windows it is an exclusive `LockFileEx` or `msvcrt.locking` lock on a byte range that includes byte 0; overlapping ranges exclude each other.
4. If another process holds the lock, the command says so once on standard error, naming the lock file, and waits with no time limit until the holder gives it up. A holder that never ends blocks it. `describe format --write` prints:

   ```text
   describe: waiting for the lock file <directory>/.caravan-description.lock: another process holds it
   ```

5. On Unix, once the lock is granted, the command checks that the file it locked is still the lock file (the same device and inode as the file now at the lock file's path). A holder removes the lock file as it gives it up, so a command that waited may hold a lock on a removed file while another command has created a new one; it then starts again from step 2.

### Giving it up

When the command has replaced the description, or has decided to write nothing, or fails, it removes the lock file and then closes it, which releases the lock. A command that is killed leaves an empty, unlocked `.caravan-description.lock` behind. It is harmless: the next command takes it at once and removes it. On Windows the lock file is not removed and stays in the directory.

Do not delete the lock file by hand while a command is running: a second command would then create a new one and get in beside the first, and a command keeping the version could put an old version back.

A lock file left by a killed command belongs to the user who ran it and has that user's umask. In a directory where another user cannot open or remove it (a sticky directory such as `/tmp`, with a umask of `077`), other users' commands cannot take the lock and refuse to write, with the message below, until the owner's next command removes it or it is deleted.

### When it cannot be taken

The lock cannot be taken when the lock file cannot be created or opened (for example in a directory the process cannot write), when something other than an empty regular file has its name, when the system refuses the lock (a file system without locks), or on a system that offers no file lock at all. A command then goes on without changing anything, to find out whether there is anything to write:

- If there is nothing to write (the file already holds the bytes the command would write, such as a file already in its exact form), it succeeds as it would with the lock. A file with a fault it cannot repair is still refused with its diagnostic.
- If it would have to replace the description, it fails instead, before it creates any temporary file, and says which lock could not be taken and why. `describe format --write` exits with status `2` and prints:

  ```text
  describe: cannot write <file>: the description lock <directory>/.caravan-description.lock could not be taken (<reason>); nothing was written
  ```

No command writes a description without the lock.

### The second read

A command that keeps what the file states (an export given no version, or a formatter) reads the file again immediately before replacing it. If the bytes are not the ones it first read, a program that does not take the lock has written the file meanwhile, and the command starts over from the read. After eight attempts it writes nothing and fails, saying that the file kept changing. An export given a version does not read the file again: what it writes does not depend on what the file held.

### Replacing the file

A command always writes a temporary file in the description's own directory and renames it over the description; it never truncates the description and writes it in place. A reader therefore sees either the old bytes or the new bytes. The temporary file is removed on any failure the process survives.

- The new file keeps the nine permission bits (read, write and execute for owner, group and others) of the one it replaces; set-user-ID, set-group-ID and the sticky bit are not carried over. It belongs to the user who ran the command, and its group is that user's or the directory's, as the system decides for any new file. The guarantee is about the bits, not about who they admit: when the owner or group differs from the replaced file's, the same bits admit other users.
- The temporary file never holds the description's bytes with a permission bit the description does not have: for an existing description it is created with mode `0600` and given the description's bits before anything is written to it.
- A description the process may not write is not replaced. A command with nothing to write does not ask; when a command is about to replace a description it cannot open for writing, it fails with the system's error and changes nothing, although a rename would succeed.
- After the rename, the description's modification time is set to the current time. The temporary file was written before the rename, so a build that started while it was being written would otherwise find the description older than itself and take it as unchanged.
- The copy of the description that `generate` writes never has a permission bit that the description it was copied from does not have (nor one that a copy already in `--out` does not have). Its bits and its bytes are taken from one reading of that description. As above, this is about the bits: the copy belongs to the user who ran `generate`, in a group the system chooses, so in another directory the same bits can admit another group.
- The description's directory must be writable, since the lock file and the temporary file are created there; a writable description in a read-only directory cannot be replaced.
- A symbolic link at the description's path is replaced by the new file, not written through.
- A command that is killed can leave its temporary file beside the description, which is then either the old one or the new one. The leftover can be deleted. Its name is `.caravan-export.<…>.tmp` (the Rust SDK), `.<hex>.tmp` (the Python SDK) or `.caravan-format.<…>.tmp` (`describe`).

### What you can rely on

After one of these commands has published a version, an overlapping one of them that keeps the file's version does not put the old version back. This holds among commands running on one system: processes of one or several users, containers on one kernel, any `TMPDIR`, any spelling of the path.

### What remains

- A program other than these commands that writes the file between a command's second read and its rename, or at any time while an export given a version runs, is not excluded: its write can be lost, or can overwrite the export's.
- On a file system on which the lock call fails, and on a system that offers no file lock, the commands refuse to write a description that needs changing.
- Two operating systems sharing the directory through a file-sharing layer (a Windows host and a Linux container or WSL working on one checkout, a network file system): whether a lock taken on one side is seen on the other depends on that layer, and is not tested by this repository. Between two Linux containers sharing a folder from a Windows host, the lock was observed to hold.
- On Windows the rule is implemented but has not been exercised by this repository's tests, and the lock file stays in the directory there.
