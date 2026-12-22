package checks

import java.io.File

/** The class path a program runs with, read from the running process. */
object ClassPath:
  def own: String = sys.props("java.class.path")

  /** The jars of Cats and Cats Effect on `classPath`, by name and version, in order. */
  def effectLibraries(classPath: String): List[String] =
    classPath.split(File.pathSeparator).toList.map(entry => entry.split("[/\\\\]").last)
      .filter(_.startsWith("cats-")).map(_.stripSuffix(".jar")).sorted
