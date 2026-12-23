// Two Scala applications that use the SDK as an author does, one with plain futures and one with Cats Effect. Each
// holds the Java file generated from its description beside its Scala sources. The runtime is read from the
// repository the property candidate.repo names (a file URL: nothing is published), and Cats Effect is a dependency
// of `effects` alone: the SDK does not know it, and `futures` runs without it.
ThisBuild / scalaVersion := "3.10.1"
ThisBuild / resolvers += "candidate" at sys.props.getOrElse("candidate.repo", "file:///candidate")

// What both applications compile for themselves: how a check is made and printed, and a server on loopback. It is a
// source folder and not a project, so neither application depends on a third one.
lazy val application = Seq(
  Compile / unmanagedSourceDirectories += (ThisBuild / baseDirectory).value / "shared" / "src" / "main" / "scala",
  libraryDependencies += "build.caravanserai" % "caravan-rpc" % "0.1.0",
  javacOptions ++= Seq("--release", "17", "-Xlint:all", "-Werror"),
  scalacOptions ++= Seq("-release", "17", "-Werror", "-deprecation", "-feature"),
  // Each program runs in a process of its own: its class path is the module's and its exit status its own.
  fork := true
)

lazy val futures = (project in file("futures"))
  .settings(application)

lazy val effects = (project in file("effects"))
  .settings(application)
  .settings(libraryDependencies += "org.typelevel" %% "cats-effect" % "3.7.1")

// The generator is a program, not part of an application: `generator/runMain caravan.rpc.generator.Main generate ...`.
lazy val generator = (project in file("generator"))
  .settings(
    autoScalaLibrary := false,
    crossPaths := false,
    libraryDependencies += "build.caravanserai" % "caravan-rpc-generator" % "0.1.0",
    fork := true
  )
