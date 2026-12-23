// A stand-in build, never shipped. Its one job is to make sbt fetch, with the network on, its own jars, Scala 3.10.1
// (library, compiler and the bridge sbt compiles with) and Cats Effect 3.7.1, so that the Scala consumers build with
// the network off. It names none of the SDK's artifacts: the preparation does not need the SDK built.
ThisBuild / scalaVersion := "3.10.1"

lazy val root = (project in file("."))
  .settings(
    name := "prepare",
    libraryDependencies += "org.typelevel" %% "cats-effect" % "3.7.1"
  )

// The consumers run the generator from a Java-only project that forks; its tasks need sbt's forking support.
lazy val gen = (project in file("gen"))
  .settings(
    name := "gen",
    autoScalaLibrary := false,
    crossPaths := false,
    fork := true
  )

// The SDK's parent pom imports the JUnit bill of materials, and every build that resolves the SDK must read that
// pom too (the SDK's own artifacts are not here, but their parent's imports are third-party).
gen / libraryDependencies += ("org.junit" % "junit-bom" % "6.1.3").pomOnly()
