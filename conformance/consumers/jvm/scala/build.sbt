// A Scala application that uses the SDK as an author does. The runtime is its one dependency, read from the
// repository the property candidate.repo names (a file URL: nothing is published). The generator is a program, not
// part of the application, so it lives in a Java-only project of its own that the application does not depend on:
// `generator/runMain caravan.rpc.generator.Main generate ...` writes the Java files, which sbt then compiles with
// the Scala sources, as the guide says.
ThisBuild / scalaVersion := "3.10.1"
ThisBuild / resolvers += "candidate" at sys.props.getOrElse("candidate.repo", "file:///candidate")

lazy val root = (project in file("."))
  .settings(
    name := "scala-consumer",
    libraryDependencies += "build.caravanserai" % "caravan-rpc" % "0.1.0",
    javacOptions ++= Seq("--release", "17", "-Xlint:all", "-Werror"),
    scalacOptions ++= Seq("-release", "17", "-Werror", "-deprecation", "-feature")
  )

lazy val generator = (project in file("generator"))
  .settings(
    name := "generator",
    autoScalaLibrary := false,
    crossPaths := false,
    libraryDependencies += "build.caravanserai" % "caravan-rpc-generator" % "0.1.0",
    // Every task runs in a process of its own, as the generator ends with an exit status; its folder is the
    // working folder of that process, and the scenario gives it absolute paths.
    fork := true
  )
