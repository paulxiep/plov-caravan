# caravan-rpc for the JVM

Caravan's JVM SDK. A Java or Scala application describes a boundary in one [interface description](../../wire/interface.md), generates one Java file from it, implements the generated provider interface, and calls it through the generated caller view, in one process or over [Wire 2](../../wire/wire-v2.md).

**Status: in development, nothing published.** What exists today:

- the Maven build: a parent and two artifacts, `build.caravanserai:caravan-rpc` (the runtime) and `build.caravanserai:caravan-rpc-generator` (the generator, a separate artifact that depends on the runtime);
- the description reader, formatter and writer (`caravan.rpc.description`): a file's bytes are read into an immutable model or refused with one diagnostic, as the format states its rules, steps and positions; the one byte form is written back exactly; the digest is the SHA-256 of the file's bytes;
- the JSON value model (`caravan.rpc.json.JsonValue`): the immutable values a description's defaults hold;
- the SDK's own JSON codec (`caravan.rpc.internal.json`): a strict reader that keeps every name, token and position and says whether a request's fault lies in the body or in its arguments, a writer that refuses what breaks a rule, and number text that spells a double as ECMAScript does on every JDK;
- the generator: one Java file per description, with the writing rules and `--check` below;
- the runtime's author surface: the typed handle, the call context, optional arguments, the errors, and calls to a provider **in the same process**.

**There is no client for a remote peer yet.** Asking for one (`client(…, ClientOptions.defaults().withUrl(…))`, or a client from a caller binding) throws `UnsupportedOperationException`. Wire 2 over HTTP, the server side and settings come next.

The runtime depends on nothing but the JDK. Artifacts are Java 17 bytecode and run on Java 17 and later.

## Build and test

Everything builds in Docker; nothing needs a JDK or Maven on the host. From the repository's root, with the Maven image in `MAVEN` and a folder of your choosing as the Maven repository (`$HOME/.m2` below):

```sh
MAVEN=maven:3.10.3-eclipse-temurin-27
docker run --rm -v "$PWD":/src -v "$HOME/.m2":/root/.m2 -w /src/rpc/jvm "$MAVEN" mvn -B verify
```

The tests read the shared case files where they are in the repository (`conformance/wire/testdata/canonical/`, `testdata/interface/`, `conformance/testdata/descriptions/`, `testdata/wagons/java-heads.json`, `conformance/consumers/typescript/billing.interface.json`), so run them from a checkout. The generator's tests compile generated files with the JDK's compiler in process, at `--release 17` with `-Xlint:all -Werror`. The build refuses a runtime dependency of any scope but `test` (the enforcer's `no-runtime-dependency` rule), and two builds of one tree give the same jar bytes (`project.build.outputTimestamp` is fixed).

To build with no network, resolve the build's plug-ins and test dependencies once, then build offline. `go-offline` does not fetch what Surefire resolves only when tests run (the JUnit Platform provider and launcher), so those are fetched by name:

```sh
MAVEN=maven:3.10.3-eclipse-temurin-27
GET=org.apache.maven.plugins:maven-dependency-plugin:3.11.0
docker run --rm -v "$PWD":/src:ro -v "$HOME/.m2":/root/.m2 -w /src/rpc/jvm "$MAVEN" sh -c "
  mvn -B $GET:go-offline &&
  mvn -B $GET:get -Dartifact=org.apache.maven.surefire:surefire-junit-platform:3.7.0 &&
  mvn -B $GET:get -Dartifact=org.junit.platform:junit-platform-launcher:6.1.3"
docker run --rm --network none -v "$PWD":/src -v "$HOME/.m2":/root/.m2 -w /src/rpc/jvm "$MAVEN" mvn -B -o verify
```

## Generate

```sh
java -cp caravan-rpc-generator-0.1.0.jar:caravan-rpc-0.1.0.jar caravan.rpc.generator.Main \
  generate [--caller] [--check] [--package <name>] [--output <directory>] <name.interface.json>...
```

| Option | Meaning |
|---|---|
| (none) | A provider binding: the caller view, `Provider`, `Blocking`, the argument and input records, and a `WAGON` handle that can be provided and called in process |
| `--caller` | A caller binding, for an application that only calls a remote peer: no `Provider`, no input records; `WAGON` is a `caravan.rpc.Caller` and cannot be provided |
| `--output <directory>` | Where the file goes; by default beside the description |
| `--package <name>` | The file's package; by default the output directory's name. Either way it is ASCII identifiers that are not reserved words, joined by dots, and its first segment is not `java`: the JVM loads no class of an application in `java` or below it (`SecurityException: Prohibited package name`), so `src/main/java` itself is not an output directory without `--package`; `javax`, `javafx` and `org.java.orders` are fine. A package the rule refuses is refused before anything is written, in `--check` too |
| `--check` | Write nothing; exit 0 when every file is what `generate` would write, 1 otherwise, saying for each file `missing`, `stale` (generated from other bytes of the description) or `differs` (edited below the marker, or written by another version of the generator) |

The file is named after the interface (`Billing.java`). Its first line is the generator's and is the command that writes the file again when run in the file's own directory: `// Generated by caravan-rpc. Do not edit; run: caravan-rpc-generator generate [--caller] [--package <name>] [--output .] <path>`, with `--package` when the package is not the directory's name and `--output .` when the description is in another directory. Run with `--package org.myorders --output outputs inputs/billing.interface.json`, the file `outputs/Billing.java` begins `… generate --package org.myorders --output . ../inputs/billing.interface.json`. A diagnostic names the file and the command as seen from the directory the generator was run in, with the options it was given. Every word of both commands that comes from a name or a path, the package included, is written so a POSIX shell gives it back unchanged: `org.b$orders` is written `'org.b$orders'`. Then come the package and the marker the wagon list reads ([`wire/wagons.md`](../../wire/wagons.md)): `@caravan.rpc.generated.Wagon({"java", "<path>", "<Interface>", "<version>", "sha256:<digest>"})`, or `@caravan.rpc.generated.Caller(…)` for a caller binding. `<path>` is the description's path from the generated file, with `/`, so the same tree gives the same bytes under any root, and on every JDK from 17 (a number default is written in the SDK's own shortest spelling, never `Double.toString`). The description is embedded byte for byte, in pieces below the class-file limit, and checked against the marker when the file is first used: a file whose embedded description does not match its marker fails to load and says to generate it again.

Writing rules:

- A file that does not begin with the generator's first line is the author's and is never replaced. A file the generator wrote is its own only when its first line is exactly the command its own package line and marker give, in its directory, and that marker names this binding, description and interface; generate then writes it in the package asked for now (a package change). A first line edited, naming another command, description or binding than the marker, or a package line not the generator's, makes the file the author's: generate refuses it, writing nothing in the whole run, and `--check` reports it.
- Two descriptions that would write one file are refused, naming both: one interface twice, names that differ only by case, a provider and a caller binding of one interface in one directory, or a file in the directory that a file system ignoring case takes for the target.
- A directory on the command line, or on the way to a description, may be an alias (a link to a directory, or a path through `..`): it is resolved once to the real directory, and the path the file states, the collision checks and the write all use that, so an alias and the real path give the same bytes and the same marker. The description itself and the generated file are never links: a link there is refused.
- The wagon list (`caravan wagons`) keeps its stricter rule: it does not pass a link while scanning. Scan from the real root of the tree, not through an alias.
- Every check runs, for every description given, before anything is written. Each file is written whole beside its destination and then renamed over it. A refusal writes nothing; a failure while writing (a full disk, say) removes the generator's own new files and puts back what was there.
- Status: 0 written (or nothing to do), 1 a refusal or a `--check` finding, 2 a usage or I/O error (a path the system cannot name, such as a name that is not ASCII under `LANG=C`, is one).

## The generated file

One public interface, with no import; JDK and runtime types are written in full, and the plumbing is private interface methods whose names begin with `$`.

```java
// provider side
final class Ledger implements Billing.Provider {
  public CompletionStage<Billing.Receipt> charge(CallContext ctx, Billing.ChargeInput args) { … }  // defaults applied
  public CompletionStage<Void> refund(CallContext ctx, Billing.RefundInput args) { … }
}

Caravan rpc = Caravan.inProcess();
rpc.provide(Billing.WAGON, new Ledger());

// caller side
Billing billing = rpc.client(Billing.WAGON);
CompletableFuture<Billing.Receipt> receipt = billing.charge(CallContext.background(), Billing.ChargeArgs.of("c1", 250).withCurrency("USD"));
Billing.Blocking blocking = rpc.blocking(Billing.WAGON);   // waits, and throws Billing.CardDeclined as declared
```

- `<Method>Args` is what a caller gives: `of(…)` takes the parameters without a default; `withX(…)` sets any parameter. A parameter with a default is a `caravan.rpc.Opt`: left out (`Opt.absent()`), given null (`Opt.of(null)`, only where the type is nullable) and given a value stay apart.
- `<Method>Input` is what a provider receives: every default applied.
- A struct is a record; a non-null `boolean`, `integer` or `number` is a primitive, a nullable one boxed; `bytes` is `byte[]` (and the record then compares its content); a list is `java.util.List`, a map `java.util.Map<java.lang.String, …>`.
- An enum keeps each value on the wire: `wire()` gives it, `fromWire(String)` returns an `Optional`.
- A declared error is an unchecked exception with `CODE`, and `details()` typed when the error has details.
- A Scala project can keep the file in `src/main/java`; sbt compiles it with the Scala sources (see "Names for Scala" below).

## Names

The wire keeps a description's names as written; each Java name is found by one total rule per scope.

| Scope | Rule |
|---|---|
| Methods | the camelCase form ([`wire/interface.md`](../../wire/interface.md) §7), with one trailing `_` for a reserved word of Java (a JLS 3.9 keyword, `true`, `false`, `null`): `goto` → `goto_`; and for `sealed`, `permits`, `java` and `caravan` (see below). A method named like one of `Object`'s overloads it. |
| Parameters, struct fields | the same, and a trailing `_` also for a name a record component may not have (`clone`, `finalize`, `getClass`, `hashCode`, `notify`, `notifyAll`, `toString`, `wait`), for `of` (the factory), for `java` and `caravan` (a field of that name would hide the package of that name, JLS 6.4.2), and for `sealed` and `permits` (see below) |
| Enum constants | `a`–`z` become `A`–`Z`; digits and `_` are kept; every other code point becomes `_x` and six lowercase hexadecimal digits; `x` goes first when the result is empty, starts with a digit or is exactly `_`: `in-progress` → `IN_x00002dPROGRESS`, `X` → `_x000058`, `9` → `x9` |
| Nested types | the names `Provider`, `Blocking`, `WAGON` and `EnumDesc`, the interface's own name, and every name ending in `Args` or `Input` are reserved. A declared error or named type with a reserved name takes a trailing `_` (`__` for the interface's own name), whether or not a method claims it today; the generated helpers keep their plain names (`Provider`, `Blocking`, `ChargeArgs`, `ChargeInput`), except a helper named like the interface, which takes `_` |

Reserving the nested names means that adding a method in a minor version never changes which type an existing name denotes: a type `ChargeArgs` is `ChargeArgs_` from its first version, so a later method `charge` takes `ChargeArgs` without moving it, and a caller written against 1.0.0 compiles and runs unchanged against 1.1.0.

**Names that differ only by case.** A JVM class file is named after its class (`Billing$ChargeArgs.class`), and a file system that ignores case (the default on macOS and Windows) cannot hold two names that differ only by case. The generator therefore refuses two nested names that differ only by case, naming both, and writes nothing. The rule above does not cover this: a type `Chargeargs` is generated as it is at 1.0.0, and a 1.1.0 that adds a method `charge` (whose arguments record is `ChargeArgs`) is refused. Rename the type in the description, or keep such a method out of the interface. `WAGON` and `EnumDesc` are reserved for Scala: a Scala compiler reading the Java source takes a nested type `WAGON` for the handle's field, and types the constants of a nested enum `EnumDesc` as `java.lang.Enum.EnumDesc`.

The interface's own name never changes what the file means: inside the interface the file writes a nested type by its simple name and calls its plumbing by simple name through lambdas, never qualified by the interface's name, so an interface named `WAGON`, `EnumDesc`, `Provider`, `Object`, `String`, `Record` or like any type the file writes compiles as any other.

**Names for Scala.** Scala 3 compiles the generated file as source when it sits in `src/main/java` of an sbt project. Every contextual keyword of JLS 3.9 (`exports`, `module`, `open`, `opens`, `permits`, `provides`, `record`, `requires`, `sealed`, `to`, `transitive`, `uses`, `var`, `when`, `with`, `yield`), every Scala keyword Java does not reserve (`def`, `derives`, `end`, `export`, `extension`, `given`, `implicit`, `lazy`, `macro`, `match`, `object`, `override`, `then`, `trait`, `type`, `using`, `val`) and the package-like names `java`, `javax`, `caravan` and `scala` were compiled as a method, a parameter and a field with Scala 3.10.1, in both bindings. Exactly these failed, and take `_`:

| Name | As | Why Scala refuses it |
|---|---|---|
| `sealed`, `permits` | method, parameter, field | read as the sealed-class modifier and `permits` clause |
| `java`, `caravan` | method | Scala looks members and packages up in one namespace: the method hides the package every type in the file is written from, a cyclic reference (as a parameter or field they already take `_`) |

The other names compile unchanged; in Scala source, a Scala keyword is then written in backquotes (``b.`yield`(ctx, args)``).

## Limits

A description the format accepts may still hold more than one Java file can. The generator refuses it before writing anything, naming the type or method. The counts below are ceilings with a margin; a description within them can still be refused by the computed limit of the last row, and is never written as a file that does not compile:

| Limit | Why |
|---|---|
| 254 parameter slots in a struct, and in one method's parameters (a non-null `integer` or `number` takes two) | a record's canonical constructor takes at most 255 slots, `this` included |
| 60,000 bytes of component names in one record | the record's attributes stay below one constant |
| 2,000 values in one enum (a value longer than 60,000 bytes counts once for each piece) | the enum's static initializer stays below 64 KiB of code |
| 60,000 characters in one enum constant's name | a name is one class-file constant |
| 60,000 bytes in any member's Java name | the generator's ceiling: a name is one class-file constant, and javac makes longer names from some (`lambda$name$0`) |
| 1,000 methods; 2,000 declared errors and named types | the interface's constant pool stays below 65,535 entries |
| 1,000 values in one default; 5,000 in one method's defaults | each default is built by its own method, below 64 KiB of code, in the input record's constant pool |
| 255 bytes in a nested class file's name (`Billing$ChargeArgs.class`); 128 characters in the interface's name | file systems; the wagon list |
| 4 MiB for the description and for the generated file | what the wagon list reads |
| 65,535 bytes in the JVM descriptor and in the generic signature of every method and constructor the file declares, and in every class name with its package | each is one class-file constant; the generator computes them from the types it writes, package and nested names included (a struct of 230 fields that are lists nested 17 deep has a constructor signature of 74,523 bytes, and is refused) |

Every text the file holds (a wire name, a default, an error code, an enum value, the embedded description) is written by one writer, which splits a text longer than one class-file constant (65,535 bytes of modified UTF-8) into pieces, never inside a surrogate pair, joined when the file is first used.

## Runtime API

Package `caravan.rpc`:

| Type | Members |
|---|---|
| `Caravan` | `inProcess()`; `provide(Wagon<C, P, B>, P)` (a later call replaces the provider); `client(Caller<C, B>)`, `client(Caller<C, B>, ClientOptions)`; `blocking(Caller<C, B>)`, `blocking(Caller<C, B>, ClientOptions)` |
| `Caller<C, B>` | the handle of a caller binding: `name()`, `version()`, `digest()`, `identity()`, `descriptionPath()`, `description()` |
| `Wagon<C, P, B>` | a `Caller` that can be provided: `providerType()` |
| `CallContext` | `background()`, `withDeadline(Instant)` (keeps the earlier deadline), `withTimeout(Duration)`, `deadline()` |
| `ClientOptions` | `defaults()`, `withUrl(String)`, `url()` |
| `Opt<T>` | `absent()`, `of(T)`, `isPresent()`, `get()`, `orDefault(Supplier)` |
| `RpcError` | the root of every error the SDK throws, unchecked; `unwrap(Throwable)` removes `CompletionException` and `ExecutionException` layers |
| `RpcRemoteError`, `RpcDeclaredError` | an error the peer answered with: `code()`, `details()`; declared errors extend `RpcDeclaredError` |
| `RpcContractError` | the call broke the contract before reaching a provider: `status()`, `code()` (`no-provider`, `bad-argument`) |
| `RpcInterruptedError` | a blocking call's thread was interrupted; the call is cancelled and the interrupt status kept |

Package `caravan.rpc.description` reads, formats and writes descriptions (`Descriptions.read`, `format`, `write`, `digest`) into an immutable model. A parameter's default is `Param.defaultValue()`, an `Optional<caravan.rpc.json.JsonValue>`: empty when the parameter has no default, `JsonValue.NullValue.NULL` when the default is JSON `null`.

Package `caravan.rpc.json` is the JSON value model: `JsonValue`, sealed, with `NullValue`, `BooleanValue`, `NumberValue`, `StringValue`, `ArrayValue` and `ObjectValue` (members in the order given), each immutable. A `NumberValue` is finite and is made only by `of(double)`, `of(long)` or `parse(String)`: its `text()` is a JSON number token and its `value()` the double nearest to what the token denotes, derived from it, so the two never disagree. `parse` keeps a token as written (`1.0` stays `1.0`, a number apart from `1`); `of(-0.0)` is `0`, as JSON writes it. Reading and writing JSON text stay internal.

Package `caravan.rpc.generated` is for generated code only: the marker annotations `Wagon` and `Caller` (class retention), and the plumbing the file calls.

A call to a provider in the same process runs the provider on the caller's thread and hands back its stage: results and errors pass through as the provider gave them, cancelling the caller's future cancels the provider's when it is a `Future`, and the runtime never calls `toCompletableFuture()` on a provider's stage.

## Layout

| Path | What it holds |
|---|---|
| `pom.xml` | The parent: Java 17, pinned plug-ins, a fixed archive time, JUnit for tests |
| `runtime/` | `caravan-rpc`: `caravan.rpc` (the author surface), `caravan.rpc.generated` (what generated files call), `caravan.rpc.description`, `caravan.rpc.json`, `caravan.rpc.internal.json`, with their tests |
| `generator/` | `caravan-rpc-generator`: `caravan.rpc.generator`, with fixtures under `src/test/resources/fixtures` and author code compiled against generated files under `src/test/resources/authors` |

`caravan.rpc.internal.json` is public so that the SDK's own parts can use it; it is not an API for applications and carries no compatibility promise.
