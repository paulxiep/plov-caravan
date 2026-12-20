package caravan.rpc.generator;

/**
 * What a generated file states about itself, as one value: the binding (provider or caller), the
 * package, the name of the directory the file is in, the description's path from that directory,
 * and the interface. The file's first line, its package line and its marker are all written from
 * it, and the generator decides whether a file that is there is its own by comparing it with the
 * header that file's own lines give ({@link #owns}).
 *
 * <p>The first line is the command that writes the file again when run in the file's directory:
 * {@code --package} when the package is not the directory's name (which is otherwise the package),
 * {@code --output .} when the description is in another directory (the output directory is
 * otherwise the description's). It holds no path from above that directory, so it is the same
 * wherever the tree is.
 */
record Header(boolean caller, String packageName, String directoryName, String path, String interfaceName) {
  /** The command the first line states. */
  Command command() {
    return new Command(caller, packageName.equals(directoryName) ? null : packageName, path.contains("/") ? "." : null, path);
  }

  /** The file's first line. */
  String firstLine() {
    return Command.FIRST_LINE_START + command().text();
  }

  /** The file's package line. */
  String packageLine() {
    return "package " + packageName + ";";
  }

  /**
   * Whether {@code existing}, the header an existing file's own lines give, is this file's: the
   * same binding, description path and interface. The package may differ; generate then writes the
   * file in the package asked for now.
   */
  boolean sameFileAs(Header existing) {
    return existing.caller == caller && existing.path.equals(path) && existing.interfaceName.equals(interfaceName);
  }

  /**
   * Whether the file whose first line is {@code firstLine} and whose second line is {@code
   * packageLine}, with a marker read in full as {@code marker}, in a directory named {@code
   * directoryName}, is this file's: its first line is exactly the one its own package line and
   * marker give (the generator's, not edited), and that header is {@linkplain #sameFileAs the same
   * file}. A first line that names another command, description or binding than the marker, or a
   * package line that is not the generator's, makes the file the author's.
   */
  boolean owns(String firstLine, String packageLine, Head.Read marker) {
    Header existing = existing(firstLine, packageLine, marker, directoryName);
    return existing != null && sameFileAs(existing);
  }

  /**
   * The header of an existing file, when its first line is exactly what its package line and
   * marker give; {@code null} otherwise (an author's file, or one whose lines disagree).
   */
  static Header existing(String firstLine, String packageLine, Head.Read marker, String directoryName) {
    if (marker.kind() != Head.Kind.WAGON && marker.kind() != Head.Kind.CALLER) {
      return null;
    }
    if (!packageLine.startsWith("package ") || !packageLine.endsWith(";")) {
      return null;
    }
    String packageName = packageLine.substring("package ".length(), packageLine.length() - 1);
    if (!Packages.grammatical(packageName)) {
      return null;
    }
    Header existing = new Header(marker.kind() == Head.Kind.CALLER, packageName, directoryName, marker.file(), marker.name());
    return firstLine.equals(existing.firstLine()) ? existing : null;
  }
}
