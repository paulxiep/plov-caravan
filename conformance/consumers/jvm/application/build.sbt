// The movable Orders application: one build, a program for each distribution. No source is written twice: a program is
// a list of folders it compiles, so the same Orders is compiled over a provider's binding and over a caller's, with the
// Billing written in Scala or the one written in Java. Each folder under java/ and scala/ holds one package.
//
// The runtime is the one dependency, read from the repository the property candidate.repo names (a file URL: nothing is
// published). bindings/provider and bindings/caller are what application.sh has the generator write before the build.
// `stage` copies the jars of each program's class path into target/stage/<program>.
ThisBuild / version := "0.1.0"
ThisBuild / scalaVersion := "3.10.1"
ThisBuild / resolvers += "candidate" at sys.props.getOrElse("candidate.repo", "file:///candidate")

lazy val stage = taskKey[Unit]("Copies the jars of the class path into one folder")

def program(name: String, parts: Seq[String]*): Project = {
  val folders = parts.flatten.distinct
  val withScala = folders.exists(_.startsWith("scala/"))
  Project(name, file("programs") / name).settings(
    libraryDependencies += "build.caravanserai" % "caravan-rpc" % "0.1.0",
    // A program of Java alone has nothing of Scala on its class path, nor in its jar's name.
    autoScalaLibrary := withScala,
    crossPaths := withScala,
    Compile / unmanagedSourceDirectories := folders.map((ThisBuild / baseDirectory).value / _),
    javacOptions ++= Seq("--release", "17", "-Xlint:all", "-Werror"),
    scalacOptions ++= Seq("-release", "17", "-Werror", "-deprecation", "-feature"),
    // It writes outside the build's own outputs, so sbt must not take it from its cache.
    stage := Def.uncached {
      val converter = fileConverter.value
      val to = (ThisBuild / baseDirectory).value / "target" / "stage" / name
      (Runtime / fullClasspathAsJars).value.foreach { entry =>
        val jar = converter.toPath(entry.data).toFile
        IO.copyFile(jar, to / jar.getName)
      }
    }
  )
}

val provider = Seq("bindings/provider")
val caller = Seq("bindings/caller")
val ordersInJava = Seq("java/trace", "java/web", "java/orders")
val ordersInScala = Seq("java/trace", "java/web", "scala/orders")
val billingInJava = Seq("java/trace", "java/ledger")
val billingInScala = Seq("java/trace", "scala/ledger")

lazy val javaScala = program("java-scala", provider, ordersInJava, billingInScala, Seq("java/application"))
lazy val javaOnly = program("java-only", provider, ordersInJava, billingInJava, Seq("java/application"))
lazy val scalaJava = program("scala-java", provider, ordersInScala, billingInJava, Seq("scala/application"))
lazy val callerOnly = program("caller", caller, ordersInJava, Seq("java/caller"))
lazy val serveOnly = program("serve", provider, billingInScala, Seq("scala/serve"))
lazy val mountOnly = program("mount", provider, billingInJava, Seq("java/mount"))
lazy val broken = program("broken", provider, ordersInJava, billingInJava, Seq("java/broken"))
// Not distributions: the two callers of application.sh's check of a proxy's answers.
lazy val statusJava = program("status-java", caller, Seq("java/status"))
lazy val statusScala = program("status-scala", caller, Seq("java/status", "scala/status"))

lazy val root = (project in file("."))
  .aggregate(javaScala, javaOnly, scalaJava, callerOnly, serveOnly, mountOnly, broken, statusJava, statusScala)
