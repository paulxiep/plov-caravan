# caravan-rpc for the JVM

Caravan's JVM SDK. A Java or Scala application describes a boundary in one [interface description](../../wire/interface.md), generates one Java file from it, implements the generated provider interface, and calls it through the generated caller view, in one process or over [Wire 2](../../wire/wire-v2.md).

**Status: in development, nothing published.** What exists today:

- the Maven build: a parent and two artifacts, `build.caravanserai:caravan-rpc` (the runtime) and `build.caravanserai:caravan-rpc-generator` (the generator, a separate artifact that depends on the runtime);
- the description reader, formatter and writer (`caravan.rpc.description`): a file's bytes are read into an immutable model or refused with one diagnostic, as the format states its rules, steps and positions; the one byte form is written back exactly; the digest is the SHA-256 of the file's bytes;
- the JSON value model (`caravan.rpc.json.JsonValue`): the immutable values a description's defaults hold;
- the SDK's own JSON codec (`caravan.rpc.internal.json`): a strict reader that keeps every name, token and position and says whether a request's fault lies in the body or in its arguments, a writer that refuses what breaks a rule, and number text that spells a double as ECMAScript does on every JDK;
- the generator: one Java file per description, with the writing rules and `--check` below;
- the runtime's author surface: the typed handle, the call context, optional arguments, the errors, and calls to a provider in the same process;
- the settings and the caller's side of the [start-up contract](../../wire/startup-v2.md): each client decides its callee from the settings and from what the process serves, and a refusal is thrown as `StartupRefusal`;
- remote calls over Wire 2, through the SDK's own HTTP/1.1 client (`caravan.rpc.internal.http`): one request per call over one new connection, never sent again, under one deadline;
- the server's handling of one request (`caravan.rpc.internal.dispatch`);
- serving: `run(main)` as `CARAVAN_RPC_ROLE` says, serving started in code on the SDK's own HTTP/1.1 listener (`caravan.rpc.internal.server`), the stop signals and exit statuses of the start-up contract, and a mount in an application's own `com.sun.net.httpserver.HttpServer` (see "Serving and the process");
- conformance drivers ([`conformance/drivers/jvm`](../../conformance/drivers/jvm)): typed callers, a described server and a start-up fixture, run against the shared cases;
- consumers that use the SDK as an application does ([`conformance/consumers/jvm`](../../conformance/consumers/jvm)): a Maven and an sbt project, the guides below, one application in Java and Scala whose unchanged build moves between one process and two (`application`), and callers and providers on `Future` and on Cats Effect (`async`).

The function adapters, and mounts for servlet containers and other servers, come later. A callee at a function address is refused with `function-unsupported` before any I/O: its requests must be signed by the platform, which this SDK does not do.

The runtime depends on nothing but the JDK. Artifacts are Java 17 bytecode and run on Java 17 and later.

## Two guides

Each guide builds one small application, Orders calling Billing, from an empty folder. It runs first as one process and then, from the same build, as two. [`conformance/consumers/jvm/guide.sh`](../../conformance/consumers/jvm/guide.sh) runs both guides as written here, with no network.

### Before either guide

Nothing is published, so put the runtime and the generator into a Maven file repository from a checkout of this repository. Run this at the checkout's root, with a JDK (17 or later) and Maven. Both builds read the folder's address from `CARAVAN_REPO`, so keep it set in every shell you use below.

<!-- guide:repository publish -->
```sh
export CARAVAN_REPO="$HOME/caravan-repo"
mvn -B -q -f rpc/jvm/pom.xml -DskipTests -DaltDeploymentRepository="caravan::file://$CARAVAN_REPO" deploy
```

Make an empty folder for the application and put this description of Billing in `src/main/java/orders/billing.interface.json`. The bytes matter: two-space indentation, keys in this order, one line feed at the end ([`wire/interface.md`](../../wire/interface.md)).

<!-- guide:shared src/main/java/orders/billing.interface.json -->
```json
{
  "format": "build.caravanserai.interface",
  "methods": [
    {
      "name": "charge",
      "params": [
        {
          "name": "customer_id",
          "schema": {
            "type": "string"
          }
        },
        {
          "name": "amount_cents",
          "schema": {
            "type": "integer"
          }
        }
      ],
      "result": {
        "type": "string"
      }
    }
  ],
  "name": "Billing",
  "schemaVersion": "0.1.0",
  "version": "1.0.0"
}
```

### Java with Maven

`pom.xml`:

<!-- guide:java pom.xml -->
```xml
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>orders</groupId>
  <artifactId>orders</artifactId>
  <version>0.1.0</version>

  <properties>
    <maven.compiler.release>17</maven.compiler.release>
    <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>
  </properties>

  <repositories>
    <repository>
      <id>caravan</id>
      <url>file://${env.CARAVAN_REPO}</url>
    </repository>
  </repositories>

  <dependencies>
    <dependency>
      <groupId>build.caravanserai</groupId>
      <artifactId>caravan-rpc</artifactId>
      <version>0.1.0</version>
    </dependency>
  </dependencies>

  <build>
    <plugins>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-resources-plugin</artifactId>
        <version>3.5.0</version>
      </plugin>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-compiler-plugin</artifactId>
        <version>3.16.0</version>
      </plugin>
    </plugins>
  </build>
</project>
```

`src/main/java/orders/LedgerBilling.java`, the provider:

<!-- guide:java src/main/java/orders/LedgerBilling.java -->
```java
package orders;

import caravan.rpc.CallContext;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;

final class LedgerBilling implements Billing.Provider {
  @Override
  public CompletionStage<String> charge(CallContext ctx, Billing.ChargeInput args) {
    System.out.println("billing: charging " + args.customerId() + " " + args.amountCents() + " cents");
    return CompletableFuture.completedFuture("receipt for " + args.customerId());
  }
}
```

`src/main/java/orders/Main.java`, the application. `Billing` is the file the generator writes.

<!-- guide:java src/main/java/orders/Main.java -->
```java
package orders;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.RpcTransportError;

public final class Main {
  public static void main(String[] args) throws Exception {
    Caravan rpc = Caravan.create();
    rpc.provide(Billing.WAGON, new LedgerBilling());
    rpc.run(context -> {
      try {
        String receipt = rpc.blocking(Billing.WAGON).charge(CallContext.background(), Billing.ChargeArgs.of("c1", 250));
        System.out.println("orders: " + receipt);
      } catch (RpcTransportError e) {
        System.out.println("orders: no answer, status " + e.status() + ", request written " + e.requestWritten());
      }
      return null;
    });
  }
}
```

`start.sh`, the start script. `exec` makes the JVM take the script's place, so that stop signals reach it.

<!-- guide:java start.sh -->
```sh
#!/bin/sh
exec java -cp 'target/classes:target/dependency/*' orders.Main
```

Generate `Billing.java`, beside the description. The generator is a program, so it is copied next to the build and is not a dependency of the application.

<!-- guide:java generate -->
```sh
mvn -B -q org.apache.maven.plugins:maven-dependency-plugin:3.11.0:copy -Dartifact=build.caravanserai:caravan-rpc-generator:0.1.0 -DoutputDirectory=target/generator
mvn -B -q org.apache.maven.plugins:maven-dependency-plugin:3.11.0:copy -Dartifact=build.caravanserai:caravan-rpc:0.1.0 -DoutputDirectory=target/generator
java -cp 'target/generator/*' caravan.rpc.generator.Main generate src/main/java/orders/billing.interface.json
```

Build, once:

<!-- guide:java build -->
```sh
mvn -B -q compile org.apache.maven.plugins:maven-dependency-plugin:3.11.0:copy-dependencies
```

**One process.** With no settings, `run` calls your code and the call to Billing stays in the process:

<!-- guide:java one-process -->
```sh
sh start.sh
```

<!-- guide:java one-process.out -->
```text
billing: charging c1 250 cents
orders: receipt for c1
```

**Two processes.** The same build, with settings only. In one terminal, serve Billing:

<!-- guide:java serve -->
```sh
CARAVAN_RPC_ROLE=serve:Billing CARAVAN_RPC_BIND_ADDR=127.0.0.1:8081 CARAVAN_RPC_SHARED_SECRET=local-secret sh start.sh
```

In a second terminal, in the same folder, tell Orders where Billing is:

<!-- guide:java call -->
```sh
CARAVAN_RPC_PEER_BILLING=http://127.0.0.1:8081 CARAVAN_RPC_SHARED_SECRET=local-secret sh start.sh
```

The second terminal prints the answer:

<!-- guide:java call.out -->
```text
orders: receipt for c1
```

and the first, where Billing ran, prints:

<!-- guide:java serve.out -->
```text
billing: charging c1 250 cents
```

**Provider stopped.** Stop Billing with Ctrl-C and run the call in the second terminal again. There is no local fallback and no second attempt: the caller gets an `RpcTransportError`, and `request written false` says that Billing did not run.

<!-- guide:java stopped.out -->
```text
orders: no answer, status 0, request written false
```

### Scala with sbt

The same application in Scala 3, with `Future` inside and the generated Java interfaces at the edge.

`build.sbt`. The generator is a program, so it has a Java-only project of its own that the application does not depend on.

<!-- guide:scala build.sbt -->
```scala
ThisBuild / scalaVersion := "3.10.1"
ThisBuild / resolvers += "caravan" at "file://" + sys.env("CARAVAN_REPO")

lazy val root = (project in file("."))
  .settings(libraryDependencies += "build.caravanserai" % "caravan-rpc" % "0.1.0")

lazy val generator = (project in file("generator"))
  .settings(
    autoScalaLibrary := false,
    crossPaths := false,
    libraryDependencies += "build.caravanserai" % "caravan-rpc-generator" % "0.1.0",
    fork := true
  )

// The start script needs the class path that sbt built. sbt caches what a task returns, and this one writes a file.
TaskKey[Unit]("writeClasspath") := Def.uncached {
  val jars = (Runtime / fullClasspath).value.map(entry => fileConverter.value.toPath(entry.data))
  IO.write(baseDirectory.value / "target" / "classpath", jars.mkString(java.io.File.pathSeparator))
}
```

`project/build.properties`:

<!-- guide:scala project/build.properties -->
```properties
sbt.version=2.1.3
```

`src/main/scala/orders/LedgerBilling.scala`, the provider. `asJava` turns its `Future` into the `CompletionStage` the interface asks for.

<!-- guide:scala src/main/scala/orders/LedgerBilling.scala -->
```scala
package orders

import caravan.rpc.CallContext
import java.util.concurrent.CompletionStage
import scala.concurrent.{ExecutionContext, Future}
import scala.jdk.FutureConverters.*

final class LedgerBilling extends Billing.Provider:
  override def charge(ctx: CallContext, args: Billing.ChargeInput): CompletionStage[String] =
    Future {
      println(s"billing: charging ${args.customerId()} ${args.amountCents()} cents")
      s"receipt for ${args.customerId()}"
    }(using ExecutionContext.global).asJava
```

`src/main/scala/orders/Main.scala`, the application. `asScala` turns the caller's `CompletableFuture` into a `Future`. `Billing` is the file the generator writes; sbt compiles it with the Scala sources.

<!-- guide:scala src/main/scala/orders/Main.scala -->
```scala
package orders

import caravan.rpc.{CallContext, Caravan, RpcError, RpcTransportError}
import scala.concurrent.{Await, ExecutionContext}
import scala.concurrent.duration.Duration
import scala.jdk.FutureConverters.*

object Main:
  def main(args: Array[String]): Unit =
    given ExecutionContext = ExecutionContext.global
    val rpc = Caravan.create()
    rpc.provide(Billing.WAGON, LedgerBilling())
    rpc.run { _ =>
      val line = rpc.client(Billing.WAGON)
        .charge(CallContext.background(), Billing.ChargeArgs.of("c1", 250))
        .asScala
        .map(receipt => s"orders: $receipt")
        .recover { case failure =>
          RpcError.unwrap(failure) match
            case e: RpcTransportError => s"orders: no answer, status ${e.status()}, request written ${e.requestWritten()}"
            case other => throw other
        }
      println(Await.result(line, Duration.Inf))
    }
```

An effect library takes the same stage at the edge: with Cats Effect, `IO.fromCompletableFuture(IO(billing.charge(…)))` makes the call an `IO`, and cancelling the `IO` cancels the future, which closes the connection. The SDK has no effect library of its own, so the bridge that hands a provider's `IO` to the SDK belongs to the application, and the stage it returns must cancel the `IO` when it is cancelled; [`conformance/consumers/jvm/async`](../../conformance/consumers/jvm/async) is the worked example.

`start.sh`, the start script. `exec` makes the JVM take the script's place, so that stop signals reach it.

<!-- guide:scala start.sh -->
```sh
#!/bin/sh
exec java -cp "$(cat target/classpath)" orders.Main
```

Generate `Billing.java`, beside the description:

<!-- guide:scala generate -->
```sh
sbt --server "generator/runMain caravan.rpc.generator.Main generate $PWD/src/main/java/orders/billing.interface.json"
```

Build, once. `writeClasspath` compiles and writes the class path to `target/classpath`; `--server` runs sbt in the foreground.

<!-- guide:scala build -->
```sh
sbt --server writeClasspath
```

**One process.**

<!-- guide:scala one-process -->
```sh
sh start.sh
```

<!-- guide:scala one-process.out -->
```text
billing: charging c1 250 cents
orders: receipt for c1
```

**Two processes.** The same build, with settings only. In one terminal, serve Billing:

<!-- guide:scala serve -->
```sh
CARAVAN_RPC_ROLE=serve:Billing CARAVAN_RPC_BIND_ADDR=127.0.0.1:8081 CARAVAN_RPC_SHARED_SECRET=local-secret sh start.sh
```

In a second terminal, in the same folder:

<!-- guide:scala call -->
```sh
CARAVAN_RPC_PEER_BILLING=http://127.0.0.1:8081 CARAVAN_RPC_SHARED_SECRET=local-secret sh start.sh
```

<!-- guide:scala call.out -->
```text
orders: receipt for c1
```

and in the first:

<!-- guide:scala serve.out -->
```text
billing: charging c1 250 cents
```

**Provider stopped.** Stop Billing with Ctrl-C and run the call again. No local fallback and no second attempt:

<!-- guide:scala stopped.out -->
```text
orders: no answer, status 0, request written false
```

## Build and test

Everything builds in Docker; nothing needs a JDK or Maven on the host. From the repository's root, with the Maven image in `MAVEN` and a folder of your choosing as the Maven repository (`$HOME/.m2` below):

```sh
MAVEN=maven:3.10.3-eclipse-temurin-27
docker run --rm -v "$PWD":/src -v "$HOME/.m2":/root/.m2 -w /src/rpc/jvm "$MAVEN" mvn -B verify
```

The tests read the shared case files where they are in the repository (`conformance/vectors/*.json`, `conformance/wire/testdata/canonical/`, `testdata/interface/`, `conformance/testdata/descriptions/`, `testdata/wagons/java-heads.json`, `conformance/consumers/typescript/billing.interface.json`), so run them from a checkout. Some runtime tests start JVMs of their own with the build's JDK (the counts of each remote call in a clean JVM and in one started with the JDK's HTTP retry properties; the first remote call of a fresh JVM) and open sockets on the loopback address only. The generator's tests compile generated files with the JDK's compiler in process, at `--release 17` with `-Xlint:all -Werror`. The build refuses a runtime dependency of any scope but `test` (the enforcer's `no-runtime-dependency` rule), and two builds of one tree give the same jar bytes (`project.build.outputTimestamp` is fixed).

The test classes run in alphabetical order on every machine (`surefire.runOrder` in `pom.xml`); Surefire's own default is the order in which the file system lists them, which differs between machines. To find a test class that depends on another having run or not, add `-Dsurefire.runOrder=reversealphabetical` or `-Dsurefire.runOrder=random`.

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
- In a named module, the runtime reaches the file's records through the file's own lookup, so the package needs neither `exports` nor `opens`. The one exception is a record of more than 200 parameter slots, which the SDK makes by reflection: its package must be exported or opened to the module `caravan.rpc` (`exports p to caravan.rpc;` or `opens p to caravan.rpc;`, either one), or the file fails when first used, saying so. On the class path nothing is needed.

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
| `Caravan` | `create()` (the settings are the process's environment, read when the first client is built), `create(Map<String, String>)` (these settings instead), `inProcess()` (no settings: providers in this process, or an address given in code); `maxCallsInFlight(int)` (the bound on remote calls whose I/O runs at once, on platform and virtual threads alike; unless set, 512 on platform threads and none on virtual threads; set before the first remote call); `provide(Wagon<C, P, B>, P)` (a later call replaces the provider); `client(Caller<C, B>)`, `client(Caller<C, B>, ClientOptions)`; `blocking(Caller<C, B>)`, `blocking(Caller<C, B>, ClientOptions)`; `run(Main<T>)`, `run(Main<T>, RunOptions)`; `serve()`, `serve(ServeOptions)`; `mount(Wagon...)` |
| `Main<T>` | `main(MainContext)`, what `run` calls: it may throw any exception |
| `MainContext` | `waitForMain()` (after a stop signal the process waits for `main` to return; honoured when called before the stop or inside a stop callback), `onStop(Runnable)` (run when the stop begins, before the decision whether to wait for `main`), `stopping()` |
| `RunOptions` | `defaults()`, `withBeforeReady(BeforeReady)` |
| `ServeOptions` | arguments in code for serving, which win over the settings: `defaults()`, `withWagons(Wagon...)` (instead of the role's interfaces), `withPort(int)`, `withHost(String)`, `withMaxBodyBytes(long)`, `withBeforeReady(BeforeReady)`, `withHostManagedSignals()` |
| `BeforeReady` | `beforeReady(ServingHandle)`: runs once the listener is bound, before it is ready; until it returns, health and calls answer `503` |
| `ServingHandle` | `address()` (`host:port`, an IPv6 host in brackets), `port()`, `ready()`, `draining()`, `drain()` (a future, done when the calls in flight are answered and the server is closed), `closed()`, `close()` (at once: it waits for no call and no provider). Under `serve:` a drain or close from code ends the process with `0`; under `main+serve:`, and for serving started in code, it ends the server only |
| `Mounted` | an `HttpHandler` for `Mounted.CONTEXT` (`/_caravan/`): `ready()`, `draining()`, `drain()`, `resume()`, `close()` |
| `Caller<C, B>` | the handle of a caller binding: `name()`, `version()`, `digest()`, `identity()`, `descriptionPath()`, `description()` |
| `Wagon<C, P, B>` | a `Caller` that can be provided: `providerType()` |
| `CallContext` | `background()`, `withDeadline(Instant)` (keeps the earlier deadline), `withTimeout(Duration)`, `withTrace(String traceparent, String tracestate)`, `deadline()`, `traceparent()`, `tracestate()` |
| `ClientOptions` | arguments in code, which win over the settings: `defaults()`, `withUrl(String)` (the peer's base address), `withToken(String)` (the bearer token), `withTimeout(Duration)` (30 s unless set), `withAttemptObserver(AttemptObserver)`; `url()`, `token()`, `timeout()`, `attemptObserver()`, each an `Optional` |
| `AttemptObserver` | `beforeConnect(InetSocketAddress)`: told once, just before a remote call connects; a local call and a call refused before any I/O make no attempt |
| `Opt<T>` | `absent()`, `of(T)`, `isPresent()`, `get()`, `orDefault(Supplier)` |
| `RpcError` | the root of every error the SDK throws, unchecked; `unwrap(Throwable)` removes `CompletionException` and `ExecutionException` layers |
| `RpcRemoteError`, `RpcDeclaredError` | an error the peer answered with: `code()`, `details()`; declared errors extend `RpcDeclaredError`. One can be made with an empty code; a wire response never carries one (see "What a provider's outcome becomes") |
| `RpcContractError` | the call broke the contract and no provider ran: `status()` (`0` when refused before sending), `code()` (`no-provider`, `bad-argument`, `function-unsupported`, or the code of a `400`, `404` or `413` answer) |
| `RpcAuthError` | a `RpcContractError` for a `401` answer |
| `RpcTransportError` | the call did not complete as the wire states: `status()` (`0` when no response head arrived), `code()`, `requestWritten()` (if true, the provider may have run), `timedOut()` (the message then names the deadline that ended the call), `overloaded()` (refused before anything was sent: no status, no code, nothing written, no timeout; see "Overload") |
| `RpcInterruptedError` | a blocking call's thread was interrupted: the call is cancelled, the interrupt status kept, and `requestWritten()` says whether the provider may have received the call |
| `StartupRefusal` | the settings or the wagons were refused (`wire/startup-v2.md` §4.3): `code()`, `names()` (sorted, without repeats), `line()` (`caravan-rpc: refused: <code>: <names>`); not an `RpcError` |

Package `caravan.rpc.description` reads, formats and writes descriptions (`Descriptions.read`, `format`, `write`, `digest`) into an immutable model. A parameter's default is `Param.defaultValue()`, an `Optional<caravan.rpc.json.JsonValue>`: empty when the parameter has no default, `JsonValue.NullValue.NULL` when the default is JSON `null`.

Package `caravan.rpc.json` is the JSON value model: `JsonValue`, sealed, with `NullValue`, `BooleanValue`, `NumberValue`, `StringValue`, `ArrayValue` and `ObjectValue` (members in the order given; two keys that spell one name are refused with `IllegalArgumentException`, whatever the map's own idea of equal keys), each immutable. A `NumberValue` is finite and is made only by `of(double)`, `of(long)` or `parse(String)`: its `text()` is a JSON number token and its `value()` the double nearest to what the token denotes, derived from it, so the two never disagree. `parse` keeps a token as written (`1.0` stays `1.0`, a number apart from `1`); `of(-0.0)` is `0`, as JSON writes it. Reading and writing JSON text stay internal.

Package `caravan.rpc.generated` is for generated code only: the marker annotations `Wagon` and `Caller` (class retention), and the plumbing the file calls.

A call to a provider in the same process runs the provider on the caller's thread and hands back its stage: results and errors pass through as the provider gave them (an `RpcRemoteError` with an empty code, an `AssertionError`, a cancelled stage alike), cancelling the caller's future cancels the provider's when it is a `Future`, and the runtime never calls `toCompletableFuture()` on a provider's stage. A provider that returns null instead of a stage, or whose stage refuses a completion callback, gives its caller an `IllegalStateException`.

**What a provider's outcome becomes** when it is served over the wire. Every outcome is sorted in one place, in this order; "reported" means the host's report hook receives it exactly once. A `500 internal` answer is `{"ok":false,"error":{"code":"internal","message":"…"}}`, its message one of those below and never the text of a JVM error.

| The provider gives | Answer | Reported |
|---|---|---|
| a value the result's type holds (`null` for a method that returns nothing) | `200`, the value | no |
| a value the result's type does not hold: `null` where none is allowed, another type, a non-null value for a method that returns nothing, a map with two keys spelling one name | `500 internal`, `encode result: <where>: <why>` | yes |
| null instead of a stage, or a stage that refuses a completion callback | `500 internal`, `the provider returned null, not a CompletionStage` or `the provider's stage refused a completion callback` | yes |
| a cancelled stage | `500 internal`, `the provider's stage was cancelled` | yes |
| a JVM `Error` (`AssertionError`, `StackOverflowError`, …), thrown or in the stage | `500 internal`, `the provider failed` | yes, with the error as its cause |
| an `RpcRemoteError` of any class (generated, generic or the author's own subclass) whose code is empty or whose message is null | `500 internal`, `logical error requires a non-empty string code and a string message` | yes |
| any logical error whose code or message holds half of a surrogate pair | `500 internal`, `invalid Unicode in error` | yes |
| a declared error the method lists | `200`, the code, message and details | no |
| a declared error whose details the description cannot carry | `500 internal`, `encode error details: <where>: <why>` | yes |
| a declared error the method does not list, of a generated or the author's own class | `200`, its code and message, no details | yes |
| a generic `RpcRemoteError` with no details or `JsonValue` details | `200`, the code, message and details | no |
| a generic `RpcRemoteError` with details of another type | `500 internal`, `the details of a generic remote error are a caravan.rpc.json.JsonValue, not <type>` | yes |
| an SDK failure of a call the provider made, which is not an `RpcRemoteError` (`RpcTransportError`, `RpcContractError`, `RpcAuthError`, `RpcInterruptedError`), thrown or in the stage | `500 internal`, `the provider failed`; the downstream address, method and timing are not sent | yes, with the failure as its cause |
| any other exception | `200`, the class's simple name as the code (its full name for an anonymous class, a diagnostic that can change when the source moves: declare an error for a stable code), its message or `""` | yes |

The code and message are checked before the class is looked at, so an empty code is `500 internal` on every path. Code that catches `RpcRemoteError` from a remote call never sees an empty code; from a call in the same process it sees the provider's own exception.

A provider that calls another interface decides what its own callers learn of a failure there. Letting the SDK's error through gives them a generic `500 internal`, the serving process's report keeping the detail; a provider that wants a logical answer catches the failure and throws one of its declared errors (or a generic `RpcRemoteError`). A downstream `RpcRemoteError`, a declared error of the other interface included, is a logical error and goes through the rows above: as a declared error this method does not list it is answered with its code and message only.

**Values an author gives** are checked by their content, as JSON sees them, not by Java's equality: a map whose two keys spell one name (an `IdentityHashMap` with two `new String("red")`) is refused at that map's path (`counts: the name "red" is given twice`), in arguments, results and error details at any depth; one name in two different maps is fine. A caller's argument refused this way fails with `RpcContractError` `bad-argument` and status `0` before anything is sent (no attempt, no connection); a provider's result or details is a reported `500 internal`. Other differences between Java and JSON are refused the same way: a key that is not a `String`, or is null; a non-finite number; a collection that is not a `List` where a list is described; an enum or struct value of another class.

**Limits of a remote call.** These defaults are provisional, until capacity is measured:

| Limit | Default | Memory |
|---|---|---|
| calls whose I/O runs at once (`maxCallsInFlight`) | 512 on platform threads (Java 17 to 20), none on virtual threads (Java 21 and later); a bound that is set holds on both | each running call on a platform thread holds a thread and its stack |
| one response head, line endings included | 64 KiB | up to 64 KiB per call while the head is read |
| interim `1xx` heads skipped before the final one | 8 | each read and dropped in turn, within the head bound |
| one response body | 64 MiB | starts at 64 KiB and grows as bytes arrive, to at most twice what has arrived: a peer that announces 60 MiB and sends 10 bytes costs 64 KiB, not 60 MiB |
| addresses tried for a host name | the first one resolved | |

A body is handed on whole, so the body bound is also what one reply may hold in memory: 512 calls on platform threads each receiving a full 64 MiB reply hold up to 32 GiB (512 × 64 MiB), and on virtual threads, with no bound, the number of calls is what the application starts. An application that receives large replies at volume sets `maxCallsInFlight` to what its heap can hold: bound × 64 MiB, plus the decoded values.

**Where a call goes.** A client decides its callee when it is built, so a refusal of the settings is thrown at once, and decides again at a call when the set of interfaces the process serves has changed. Two distinct generated wagons of one interface in one process (two files of it, in two packages or class loaders) are refused with `setting-collision`, naming the interface.

**A remote call** has one deadline: the client's timeout, which runs from the call, or the context's deadline when that is earlier. The error of a call that ran out of time names which one ended it, and a deadline already past when the call is made sends nothing, and is what the error names, at overload too. The future a remote call returns is the SDK's own: ending it from outside, by any of `CompletableFuture`'s methods (`cancel`, `complete`, `completeExceptionally`, `completeAsync`, `obtrudeValue`, `obtrudeException`, `orTimeout`, `completeOnTimeout`), closes the connection before the future completes, so before any dependent action runs, also when several threads end it at once; a call still waiting for a slot never sends its request. Closing the connection takes nothing back: Wire 2 has no message that cancels a call, so a provider in another process that has begun runs to its end. A stage derived from it is a plain `CompletableFuture`, and ending that stops nothing. A cancelled `CompletableFuture` fails with the JDK's `CancellationException`, which cannot say whether the request had been written; the blocking view's `RpcInterruptedError` can (`requestWritten()`). The first client in a JVM whose callee is remote loads, once, the classes a remote call uses, so the first call of a cold JVM does not spend its deadline loading them.

**The deadline and your callbacks.** The future of a remote call ends within 200 ms of its deadline, whatever the application's callbacks do: any number of them may block or compute, on this call or on others. `isDone`, `get` and `join` then show the timeout, also in a platform thread that was waiting before, and so does everything asked of the future or attached to it from then on. No callback runs on the thread that keeps the deadlines. React to a timeout with `whenComplete` or `handle`; `thenRun`, `thenAccept` and `thenApply` do not run when a call fails.

```java
rpc.client(Billing.WAGON).charge(CallContext.background(), Billing.ChargeArgs.of("c1", 250)).whenComplete((receipt, failure) -> {
  if (RpcError.unwrap(failure) instanceof RpcTransportError error && error.overloaded()) {
    // nothing was sent: shed the work, or try again later
  }
});
```

What the promise does not cover:

- **A callback itself** starts when it gets a thread. The callbacks of a call run on threads of the SDK, on virtual threads where Java has them, unless the application gives an executor (`whenCompleteAsync(work, executor)`), which is right for work that blocks or computes for long.
- **A future combined from the call beforehand** (`allOf`, `anyOf`, `copy`, `thenCompose` and the like) is, to the JDK, one more function attached to the call, and nothing tells it from the application's own. It ends as soon as a thread takes it: at once as a rule. When functions on such futures block, more threads begin the rest: within about 300 ms for 60 of them on one call. Once 64 threads are held, one more is added every 20 ms, up to 512, so it can take seconds. A thread that waits in `join()` on `allOf(call)` waits as long; one that waits on the call does not.
- **The order of callbacks.** The JDK decides it, and the thread too: callbacks attached to one call may run side by side.
- **A reply that is already there.** Its decoding is not cut short, so a reply that came whole just before the deadline can end the call after it: a second or more for tens of megabytes.
- **A virtual thread that waits** goes on when it gets a carrier, which callbacks that compute can hold.
- **A JVM out of heap.** A call whose own ending finds no memory may never end. Calls made once there is memory again are not affected.
- **More than 1,000 deadlines at one instant.** The 200 ms are tested with 128, 512 and 1,000 calls that share one deadline, on four processors, each call with a function on itself and one on `allOf` of it. More calls than that take the processors longer: of 5,000 with one deadline, some have ended after the 200 ms. None is lost, and each callback runs once. And past 4,096 ended calls whose functions on combined futures still have no thread, such a function can hold a thread that ends calls, and the next one takes 20 ms or more to come.
- On Java 21 and later replies are read on virtual threads, and callbacks that compute on as many of those as there are processors delay the reading of other replies.

**Overload.** A new remote call whose deadline has not passed is refused at once, before anything is sent, when the application's callbacks have used up what the SDK can give them. It fails with an `RpcTransportError` whose `overloaded()` is true, whose message begins `overloaded: ` and whose `status()` is `0`, with `code()` empty and `requestWritten()` and `timedOut()` false; no attempt is observed. The SDK does not try again, and it runs no provider of this process in the callee's place. Calls accepted before go on and keep their deadlines. The conditions, provisional like the limits above:

| Refused while | For at least |
|---|---|
| the callbacks of 10,000 ended calls or more wait for a thread | 1 s, by the one that waits longest |
| a callback waits and the JVM can start no more threads | 1 s |
| a function on a combined future waits, and 64 threads or more are held by others, or no more can be started | 100 ms |
| an ended call waits to be told, with the same two causes | 100 ms |
| the thread of the call itself cannot be started | at once |

The callback threads belong to the JVM, not to one `Caravan`, so one part of an application that blocks them has calls refused in every other part. The check is made as a call begins and is not a limit on what has been accepted: calls made in the moments before it shows still go out, and their callbacks add to what waits. Calls are accepted again as soon as the condition ends. At most the SDK holds 512 threads for callbacks, 512 for functions on combined futures and 512 that end calls (one as a rule; more are added while calls wait for it), besides one thread for each call whose I/O runs on a platform thread.

## Serving and the process

`run(main)` does what `CARAVAN_RPC_ROLE` says ([`wire/startup-v2.md`](../../wire/startup-v2.md) §5, §9). With no role it calls `main` on the calling thread and returns its result or throws its exception: nothing is served and no signal handler is installed. Under `serve:` it serves the role's interfaces and never calls `main`; under `main+serve:` it serves them and calls `main` beside the server. `serve(ServeOptions)` serves standalone from code, the wagons given or the role's, and returns once the listener is ready. A standalone server keeps the JVM running until it is closed, as the JDK's own HTTP server does.

```java
Caravan rpc = Caravan.create();
rpc.provide(Billing.WAGON, new LedgerBilling());
rpc.run(context -> {
  // under main+serve:, the application's own work; a stop signal interrupts this thread
  return null;
});
```

**Stop signals.** A role that serves, and serving started in code, own `SIGTERM` and `SIGINT`. The SDK installs a handler for each through `sun.misc.Signal`, reached by reflection, before the listener binds and before it starts any thread, and registers no shutdown hook. With no role, and for a mount, the JVM keeps its own handling of the signals. A start script must `exec` the JVM so that the signals reach it.

The first signal decides that the process stops, and what follows has one order:

1. Every server begins its drain: health and new authenticated calls answer `503`, admitted calls are answered.
2. `stopping()` becomes true, then the thread running `main` is interrupted.
3. The stop callbacks `main` registered with `MainContext.onStop` run, on the stop's own thread.
4. The process decides, once, whether to wait for `main`: it does when `main` called `waitForMain()` before the stop or inside a stop callback. A later call changes nothing.
5. The process waits for every drain to end, for a `main` whose own end began the stop, and for each other `main` that asked to be waited for.
6. One second in all remains for what is left: telling whether the failure of a `main` that was waited for is only its interruption, under `serve:` a before-ready hook that ended its own server and still runs, and the text queued for standard error. Then the process ends with `System.exit`, so the application's own shutdown hooks run.

So code that asks `stopping()`, sees the interrupt or runs in a callback finds every server already refusing new calls, however long a callback takes. A callback that does not return holds the stop until a second signal, and so does an `interrupt()` that the class of `main`'s thread overrides and that does not return. A callback registered after the stop began runs at once, on the thread that registers it, and cannot reverse a decision already made. A second signal, at any time and also while the shutdown hooks run, ends the process at once.

| What happens | Exit status |
|---|---|
| a stop signal | `0` once drained, whatever a `main` that is not waited for is doing |
| a second stop signal | `128 + n` at once: `143` for `SIGTERM`, `130` for `SIGINT`. Two sent with no time between them may be delivered in either order |
| `main` returns, also before the before-ready hook has (which is then not waited for) | `0` once drained |
| `main` throws, whatever it throws and also before the before-ready hook has returned | logged; `1` once drained. That is decided as `main` ends: a signal that comes after it changes nothing |
| after a signal, `main` ends because it was interrupted (an `InterruptedException`, `ClosedByInterruptException` or `RpcInterruptedError`, or a failure one of them caused) | `0` |
| after a signal, `main` fails in any other way, a clean-up that fails while the interruption leaves a try-with-resources and an exception that does not say in time what caused it included | logged; `1` when `main` is waited for, else `0`; a `main` still running at the exit is not heard of |
| under `serve:`, code drains or closes the server `run` started | `0`, decided before the call returns |
| under `main+serve:`, code drains or closes the server `run` started | none: only the server ends. `main` goes on, no callback runs, a stop signal still interrupts `main`, and how `main` ends decides the status. The JVM stays up until then, also when `run` was called on a daemon or virtual thread |
| the application calls `System.exit` | its own |

**One run for each thread.** A `run` that serves does not return, so it takes over the thread it is called on. A second one inside it, called from its `main` on that thread or from its before-ready hook, throws `IllegalStateException` before anything binds, and the first goes on; start the second on a thread of its own. Runs on separate threads are independent until the process stops, which ends them all: every `main` still running is interrupted, and each that asked is waited for. Once a stop is decided no server that owns the signals starts any more: `run` with a serving role and `serve` throw `IllegalStateException` in a stop callback, in a shutdown hook and on every other thread, also where their settings would be refused. `serve` with the signals left to the application is the application's own to stop. Inside `main`, `serve` in code, a mount and a `run` with no role are ordinary calls.

**What is logged.** The text of a failure or a report is made and written on a thread of its own, so an exception whose `getMessage()` never returns, or a standard error that takes nothing, holds up no answer, no callback and no stop. At most 256 reports wait to be written; the ones over that are dropped, and one line says how many were lost. The stop's own records (a callback, a drain or a `main` that failed) have 64 places besides. Logging is best effort: when the text of a failure does not come, or standard error takes nothing, within the last second of a stop, the line for that failure, or the one that says how many were lost, may never appear. The exit status is right all the same, so go by the status, not by a line, to tell whether the process failed.

**A start-up that fails** before any stop began (a before-ready hook that throws, a bind that fails) is not a stop. The server is closed, the handlers are put back when nothing else needs them, and `run` throws the failure once the port is free again; under `main+serve:` `main` is then interrupted, and `run` throws once it has returned. A start whose address could not be bound has served nothing, so clients call what they called before it. A server that was bound and whose hook then failed has served: with its end its interfaces are this process's no more, as with any server that closes. The process ends with `1` unless the application catches the failure and chooses its own exit. Such a run leaves nothing behind: its callbacks never run, its `waitForMain()` is forgotten, and `run` may be called again. Whichever comes first, the stop or the failed start-up, stands: a hook that fails after the stop began, or after its role's server was drained or closed from code, is logged and changes nothing.

**Refusals.** A refusal of the settings (§9.3) is one line on standard error, `caravan-rpc: refused: <code>: <names>`, and exit `2`, before any socket opens. A launch that cannot install the handlers is refused the same way as `signals-unavailable`, naming the served interfaces: under `java -Xrs`, in a run-time image built without the module `jdk.unsupported`, and when `SIGTERM` was set to be ignored before the JVM started, which no handler can undo. `SIGINT` alone ignored at launch is not refused: a shell without job control, as in a script, does that to what it starts with `&`. That signal then never reaches the process, and `SIGTERM` stops it. A mount, and serving whose signals the application keeps, throw `StartupRefusal` instead of ending the process.

**Signals left to the application.** `ServeOptions.withHostManagedSignals()` serves from code without installing a handler: nothing is refused for want of one, the SDK never ends the process, and the application drains or closes the server through its `ServingHandle` and decides the exit. It applies only with no process role, and it is the one way to serve standalone under `-Xrs`. When the last server that owns the signals is closed from code, the handlers that were there before are put back, as they are when a start fails after the handlers were installed. `closed()` and the future of `drain()` complete only after that, with the port free and the interfaces given back, so a handler installed then stays, while one installed as the SDK still has the signals is replaced by the earlier one; `close()` alone does not say that the port is free when it returns. Each such future is the caller's own: what one caller attaches to it holds up no other caller and no stop. Under `main+serve:` the signals stay the SDK's until `main` has ended.

**The listener's limits.** The SDK's own listener holds each phase of a connection to an absolute deadline, and a connection that passes one is closed. These defaults are fixed in this version:

| Limit | Default |
|---|---|
| a request head, from accepting the connection or from the end of the previous answer | 60 s |
| a whole request body, from its first read; a body that sends no byte | 60 s; 30 s |
| one answer, from its first byte | 60 s |
| what a caller still sends after an early refusal, dropped before the connection closes | 2 s and 16 MiB |
| a request in progress when the drain closes the listener | 1 s |
| one request head, line endings included | 64 KiB |
| requests served at once, from a whole head to its answer written (a request whose head is whole waits for a place, its head deadline still running) | 256 |
| connections open at once (each reads its heads on a thread of its own and holds no worker while it does) | 4096 on virtual threads, 512 on platform threads |

Connections are read on virtual threads where the JVM has them (Java 21 and later), else on platform threads; a connection that sends nothing costs a connection, never a worker. At the connection limit, the next connection accepted makes room: the oldest open connection that has sent nothing, since it was accepted or since its last answer, is closed. When every open connection has a request in progress, the new connection is closed at once, unanswered. A drain does not wait for the head limit: once the last admitted call is answered, every connection with no request in progress is closed at once.

A request is **admitted** when it gets one of the 256 places, which it can only before its head limit has passed. From then on that limit cannot end it, and it is served and answered whole, whatever begins, unless the server is closed with `close()` or the caller stops sending the body or taking the answer. A request whose head limit passes while it waits for a place is closed unanswered, and no provider is called. When a drain begins, every request not yet admitted, one that was read in full and waiting for a place included, is refused at once: `503` after authentication, `401` for a wrong credential, with no provider called and no body read. A refusal needs no place, so callers get it while every place is taken, and the drain waits only for calls that were already admitted, a provider that is still running included. `close()` waits for no provider, not even one that blocks its thread: `closed()` is done once the port and every connection are closed, also when the close comes during a drain; calls in flight lose their answers, and what a provider returns later is dropped.

**The mount.** `mount(Billing.WAGON)` gives the routes for an `HttpServer` the application owns; register them with the trailing slash, `server.createContext(Mounted.CONTEXT, rpc.mount(Billing.WAGON))`. The application owns the port, the executor, the timeouts and `100 Continue`, and the SDK sets no `sun.net.httpserver` property. The JDK's server refuses a request with repeated `Content-Length` headers itself, with its own `400`. After an early refusal the mount drops what the caller still sends, up to 16 MiB or 2 s, and then closes the exchange. A caller that keeps sending is cut off then. The JDK's server reads the request itself, so for a silent one this is only an attempt: when the caller announced a body and sends nothing, the host's read is blocked, and the connection and the handler's thread stay until the caller sends or leaves, or a limit of the host's ends the read. A mount owns its interfaces from mounting until `close()`, and the JDK's server has no lifespan protocol. Two owners of one interface (two mounts, or a mount and a listener) keep it this process's own until the last of them stops; then a plain client's calls go where the settings say. `drain()` and `resume()` set and take back a drain request; `close()` drains for good. The future `drain()` returns is done when the calls admitted before that `drain()` have been answered: calls admitted after a `resume()` do not hold it, nor does an answered caller whose body is still being dropped. A call with a good credential whose body never arrives has no answer yet, so it holds that future until its caller leaves or a limit of the host's ends the read.

A host that serves callers it does not trust arranges the rest itself: `-Dsun.net.httpserver.maxReqTime=<seconds>` ends a request that is not read in time (whole seconds, read once for the whole JVM before the first server starts; it also cuts the application's own slow uploads), and an executor with threads to spare keeps such callers from holding every handler (a virtual thread for each request, where the JVM has them). Neither closes a connection that never sends a request.

## Layout

| Path | What it holds |
|---|---|
| `pom.xml` | The parent: Java 17, pinned plug-ins, a fixed archive time, JUnit for tests |
| `runtime/` | `caravan-rpc`: `caravan.rpc` (the author surface), `caravan.rpc.generated` (what generated files call), `caravan.rpc.description`, `caravan.rpc.json`, and the internal packages `caravan.rpc.internal.json`, `.codec` (values by the description), `.settings` (the start-up contract's resolver), `.client` (a remote call and its answer), `.http` (the HTTP/1.1 client), `.dispatch` (one request on the server side), `.server` (the listener and the mount), `.process` (the stop signals and the process's stop), `.report` (what the SDK writes to standard error) and `.wire`, with their tests; the generated files the tests call are under `src/test/java/fixtures` |
| `generator/` | `caravan-rpc-generator`: `caravan.rpc.generator`, with fixtures under `src/test/resources/fixtures` and author code compiled against generated files under `src/test/resources/authors` |

The `caravan.rpc.internal` packages are public so that the SDK's own parts can use them; they are not an API for applications and carry no compatibility promise.
