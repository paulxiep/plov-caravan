package caravan.rpc.generator;

import caravan.rpc.description.DescriptionException;
import caravan.rpc.description.Descriptions;
import caravan.rpc.description.ReadDescription;
import java.io.IOException;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.LinkOption;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;
import java.util.stream.Stream;

/**
 * {@code caravan-rpc-generator generate}: the Java file of each description.
 *
 * <p>Every description is read, and every output and refusal decided, before the first file is
 * written: a run that refuses anything writes nothing. A file {@code <Interface>.java} that does
 * not begin with the generator's first line is the author's and is never replaced, nor is one
 * whose marker names another description, interface or binding. The first line is the command
 * that writes the file again from its own directory ({@link Header#firstLine}); a diagnostic
 * names the file and the command from the directory the generator was run in. Two descriptions
 * that would be written to one file are refused, naming both: one interface twice, or names that
 * differ only by case. A directory named on the command line, or on the way to a description,
 * may be an alias (a link to a directory): it is resolved to the real directory once, and the
 * path the file states, the collision checks and the write all use that, so an alias and the real path give the same bytes. The description itself and the file
 * written are never links. Each file is written whole beside its destination and renamed
 * over it; if a write fails, the files already renamed are put back as they were, so a refusal or a
 * failure leaves the directory as it was. {@code --check} writes nothing, and says apart that a file
 * is missing, stale (generated from other bytes of the description), or differs from what
 * generate writes.
 *
 * <p>Exit status: 0 when everything is written or checked; 1 when something is refused or a
 * check fails; 2 for a usage error or a failure to read or write.
 */
final class Generate {
  private Generate() {}

  /** The suffix of a description's file name. */
  static final String DESCRIPTION_SUFFIX = ".interface.json";

  static final String USAGE =
      "usage: " + Command.PROGRAM + " generate [--caller] [--check] [--package <name>] [--output <directory>] <name.interface.json>...";

  // A file name the generated file cannot state: it is written in a line comment and a string,
  // and a backslash or colon is a separator somewhere.
  private static final Pattern UNNAMEABLE = Pattern.compile("[\\\\:\\x00-\\x1f\\x7f-\\x9f\\u2028\\u2029]");

  /** What the command line asks for. */
  record Options(boolean caller, boolean check, String packageName, String output, List<String> paths) {}

  /** A finding: its message, and whether reading or writing failed (status 2). */
  private record Finding(String message, boolean io) {}

  /** A file to write: where, its new bytes, and its old ones ({@code null} when it is new). */
  private record Replacement(Path destination, byte[] bytes, byte[] old) {}

  /** Runs the command line {@code args} (after the program's name); findings go to {@code err}. */
  static int run(List<String> args, PrintStream err, FileOps ops) {
    Options options;
    try {
      options = parse(args);
    } catch (IllegalArgumentException e) {
      err.println(Command.PROGRAM + ": " + e.getMessage());
      err.println(USAGE);
      return 2;
    }
    return run(options, err, ops);
  }

  static Options parse(List<String> args) {
    if (args.isEmpty() || !args.get(0).equals("generate")) {
      throw new IllegalArgumentException("the one command is generate");
    }
    boolean caller = false;
    boolean check = false;
    String packageName = null;
    String output = null;
    List<String> paths = new ArrayList<>();
    boolean flags = true;
    for (int i = 1; i < args.size(); i++) {
      String arg = args.get(i);
      if (flags && arg.equals("--")) {
        flags = false;
      } else if (flags && arg.equals("--caller")) {
        caller = true;
      } else if (flags && arg.equals("--check")) {
        check = true;
      } else if (flags && (arg.equals("--package") || arg.equals("--output"))) {
        if (i + 1 >= args.size()) {
          throw new IllegalArgumentException(arg + " takes a value");
        }
        String value = args.get(++i);
        if (arg.equals("--package")) {
          packageName = value;
        } else {
          output = value;
        }
      } else if (flags && arg.startsWith("--package=")) {
        packageName = arg.substring("--package=".length());
      } else if (flags && arg.startsWith("--output=")) {
        output = arg.substring("--output=".length());
      } else if (flags && arg.startsWith("-")) {
        throw new IllegalArgumentException("unknown option " + arg);
      } else {
        paths.add(arg);
      }
    }
    if (paths.isEmpty()) {
      throw new IllegalArgumentException("name at least one description");
    }
    String problem = packageName == null ? null : Packages.problem(packageName);
    if (problem != null) {
      throw new IllegalArgumentException("--package " + packageName + " " + problem + "; name another package, such as --package orders");
    }
    return new Options(caller, check, packageName, output, paths);
  }

  static int run(Options options, PrintStream err, FileOps ops) {
    Plan plan = new Plan(options);
    for (String path : options.paths()) {
      try {
        plan.add(path);
      } catch (IOException e) {
        plan.findings.add(new Finding(path + ": " + reason(e), true));
      } catch (InvalidPathException e) {
        // A name the platform cannot encode (a name that is not ASCII under LANG=C, a NUL): it cannot be opened.
        plan.findings.add(new Finding(path + ": cannot be opened: the path is not one this system can name (" + e.getReason() + ")", true));
      }
    }
    if (!plan.findings.isEmpty()) {
      for (Finding finding : plan.findings) {
        err.println(Command.PROGRAM + ": " + finding.message());
      }
      return plan.findings.stream().anyMatch(Finding::io) ? 2 : 1;
    }
    if (options.check()) {
      return 0;
    }
    try {
      write(plan.replacements, ops);
    } catch (IOException e) {
      err.println(Command.PROGRAM + ": " + reason(e));
      return 2;
    }
    return 0;
  }

  private static String reason(IOException e) {
    if (e instanceof NoSuchFileException) {
      return "no such file or directory: " + e.getMessage();
    }
    return e.getClass().getSimpleName() + (e.getMessage() == null ? "" : ": " + e.getMessage());
  }

  /**
   * Writes every replacement in two steps. First each is written in full to a new file beside its
   * destination; a failure there removes those files and nothing else. Then each is renamed over
   * its destination, in order; if a rename fails, the destinations already renamed get their old
   * bytes back (or are removed, when they were new) and the files not yet renamed are removed.
   */
  private static void write(List<Replacement> replacements, FileOps ops) throws IOException {
    List<Path> temporaries = new ArrayList<>();
    try {
      for (Replacement r : replacements) {
        temporaries.add(ops.prepare(r.destination(), r.bytes()));
      }
    } catch (IOException | RuntimeException e) {
      for (Path temporary : temporaries) {
        quietly(ops, temporary);
      }
      throw e;
    }
    for (int i = 0; i < replacements.size(); i++) {
      try {
        ops.replace(temporaries.get(i), replacements.get(i).destination());
      } catch (IOException | RuntimeException e) {
        for (int j = i; j < temporaries.size(); j++) {
          quietly(ops, temporaries.get(j));
        }
        for (int j = i - 1; j >= 0; j--) {
          Replacement done = replacements.get(j);
          try {
            if (done.old() == null) {
              ops.delete(done.destination());
            } else {
              // prepare removes its own file when it fails; a failed rename leaves it, so it is removed here.
              Path back = ops.prepare(done.destination(), done.old());
              try {
                ops.replace(back, done.destination());
              } catch (IOException | RuntimeException failed) {
                quietly(ops, back);
                throw failed;
              }
            }
          } catch (IOException | RuntimeException again) {
            e.addSuppressed(again);
          }
        }
        throw e;
      }
    }
  }

  private static void quietly(FileOps ops, Path path) {
    try {
      ops.delete(path);
    } catch (IOException | RuntimeException e) {
      // Already gone, or it cannot be removed: the run reports the first failure.
    }
  }

  /** The first line of {@code bytes} as UTF-8, without a byte-order mark before it or the CR before its LF. */
  static String firstLine(byte[] bytes) {
    int start = bytes.length >= 3 && (bytes[0] & 0xff) == 0xef && (bytes[1] & 0xff) == 0xbb && (bytes[2] & 0xff) == 0xbf ? 3 : 0;
    int end = start;
    while (end < bytes.length && bytes[end] != '\n') {
      end++;
    }
    if (end > start && bytes[end - 1] == '\r') {
      end--;
    }
    return new String(bytes, start, end - start, StandardCharsets.UTF_8);
  }

  /** The second line of {@code bytes} as UTF-8, without the CR before its LF; empty when there is none. */
  static String secondLine(byte[] bytes) {
    int start = 0;
    while (start < bytes.length && bytes[start] != '\n') {
      start++;
    }
    if (start >= bytes.length) {
      return "";
    }
    start++;
    int end = start;
    while (end < bytes.length && bytes[end] != '\n') {
      end++;
    }
    if (end > start && bytes[end - 1] == '\r') {
      end--;
    }
    return new String(bytes, start, end - start, StandardCharsets.UTF_8);
  }

  /** Every description's outputs and findings, decided before anything is written. */
  private static final class Plan {
    final Options options;
    final List<Finding> findings = new ArrayList<>();
    final List<Replacement> replacements = new ArrayList<>();
    /** The descriptions done, by their real path: one named twice is generated once. */
    final Set<Path> done = new HashSet<>();
    /** The description each destination is written from, by its directory's real path and its name in lower case. */
    final Map<String, String> destinations = new HashMap<>();

    Plan(Options options) {
      this.options = options;
    }

    void refuse(String message) {
      findings.add(new Finding(message, false));
    }

    void add(String given) throws IOException {
      Path path = Path.of(given);
      Path fileName = path.getFileName();
      String name = fileName == null ? "" : fileName.toString();
      if (!name.endsWith(DESCRIPTION_SUFFIX) || name.length() == DESCRIPTION_SUFFIX.length()) {
        refuse(given + ": a description's file name is <name>" + DESCRIPTION_SUFFIX);
        return;
      }
      if (UNNAMEABLE.matcher(name).find()) {
        refuse(given + ": the file name holds a backslash, a colon, a control character or a line separator; rename the description");
        return;
      }
      // A directory on the way may be an alias (a link to a directory): it is resolved once, here,
      // and every later step (the path the marker states, collisions, the write) uses the real
      // directory. The description itself is never a link.
      BasicFileAttributes attributes = Files.readAttributes(path, BasicFileAttributes.class, LinkOption.NOFOLLOW_LINKS);
      if (attributes.isSymbolicLink()) {
        refuse(given + ": the description is a link, and the generator reads none; name the real file");
        return;
      }
      if (!attributes.isRegularFile()) {
        refuse(given + ": not a regular file; a description is one");
        return;
      }
      if (attributes.size() > Limits.FILE_BYTES) {
        refuse(given + ": the file is " + attributes.size() + " bytes; the wagon list does not read a file larger than " + Limits.FILE_BYTES + " bytes");
        return;
      }
      Path real = path.toRealPath();
      if (!done.add(real)) {
        return;
      }
      byte[] bytes = Files.readAllBytes(path);
      ReadDescription read;
      try {
        read = Descriptions.read(bytes);
      } catch (DescriptionException e) {
        refuse(e.diagnostic().spell(given));
        return;
      }
      Path directory = options.output() != null ? Path.of(options.output()) : (path.getParent() == null ? Path.of("") : path.getParent());
      // The real directory, resolved once: aliases of one directory are one directory.
      Path outReal = directory.toAbsolutePath().toRealPath();
      if (!Files.isDirectory(outReal)) {
        refuse(directory + ": not a directory");
        return;
      }
      String from;
      try {
        from = outReal.relativize(real).toString().replace(java.io.File.separatorChar, '/');
      } catch (IllegalArgumentException e) {
        refuse(given + ": there is no relative path to it from " + directory + ", which the generated file states");
        return;
      }
      if (UNNAMEABLE.matcher(from).find()) {
        refuse(given + ": its path from " + directory + " holds a backslash, a colon, a control character or a line separator");
        return;
      }
      Path last = outReal.getFileName();
      String directoryName = last == null ? "" : last.toString();
      String packageName = options.packageName();
      if (packageName == null) {
        // The package is the output directory's name, under the same rule as --package.
        packageName = directoryName;
        String problem = Packages.problem(packageName);
        if (problem != null) {
          boolean sourceRoot = outReal.endsWith(Path.of("src", "main", "java"));
          refuse(given + ": the package would be the output directory's name, " + packageName + ", which " + problem + (sourceRoot
              ? "; " + (directory.toString().isEmpty() ? "." : directory) + " is a source root: generate into the package's own directory under it (--output "
                  + Command.shellWord(directory.resolve("orders").toString()) + ") or pass --package <name>"
              : "; pass --package <name>, or generate into a directory named as the package"));
          return;
        }
      }
      Header header = new Header(options.caller(), packageName, directoryName, from, read.description().name());
      String text;
      try {
        text = JavaFile.write(read, bytes, new JavaFile.Options(packageName, options.caller(), from, directoryName));
      } catch (Refusal e) {
        refuse(given + ": " + e.getMessage());
        return;
      }
      byte[] output = text.getBytes(StandardCharsets.UTF_8);
      String self = read.description().name();
      String target = self + ".java";
      Path destination = outReal.resolve(target);
      // Messages name the file as the command line reached it, from the directory it was run in.
      Path shown = directory.resolve(target);
      if (output.length > Limits.FILE_BYTES) {
        refuse(shown + ": the file would be " + output.length + " bytes; the wagon list does not read a file larger than " + Limits.FILE_BYTES
            + " bytes");
        return;
      }
      String key = outReal + "/" + target.toLowerCase(Locale.ROOT);
      String other = destinations.putIfAbsent(key, given);
      if (other != null) {
        refuse(shown + ": both " + other + " and " + given + " would be written to this one file (one interface twice, or names that differ"
            + " only by case); generate them into separate directories");
        return;
      }
      try (Stream<Path> entries = Files.list(outReal)) {
        for (Path entry : (Iterable<Path>) entries::iterator) {
          String stored = entry.getFileName().toString();
          if (stored.equalsIgnoreCase(target) && !stored.equals(target)) {
            refuse(shown + ": the directory holds " + stored + ", which a file system that ignores case takes for " + target);
            return;
          }
        }
      }
      // The command a diagnostic suggests: this run's, from the directory it was run in.
      String command = new Command(options.caller(), options.packageName(), options.output(), given).text();
      byte[] old = existing(destination, shown, header);
      if (old == FOREIGN) {
        return;
      }
      if (options.check()) {
        if (old == null) {
          refuse(shown + ": missing; run `" + command + "`");
        } else if (!java.util.Arrays.equals(old, output)) {
          Head.Read head = Head.read(old);
          boolean stale = !head.version().equals(read.description().version()) || !head.digest().equals(read.digest());
          refuse(shown + (stale
              ? ": stale: generated from other bytes of the description; run `" + command + "`"
              : ": differs from what generate writes (edited below the marker, or written by another version of the generator); run `" + command + "`"));
        }
        return;
      }
      if (old == null || !java.util.Arrays.equals(old, output)) {
        replacements.add(new Replacement(destination, output, old));
      }
    }

    private static final byte[] FOREIGN = new byte[0];

    /**
     * The bytes of the generated file at {@code destination}, {@code null} when nothing is there,
     * or {@link #FOREIGN} when what is there is not the generator's file of {@code header}, which
     * has been refused. The file is the generator's own only when its first line is exactly the one
     * the {@link Header} of its own package line and marker gives, in this directory, and that header
     * names this binding, description and interface ({@link Header#owns}); its package may differ
     * from the one asked for now. Anything else, an edited or contradictory first line included, is
     * the author's.
     */
    private byte[] existing(Path destination, Path shown, Header header) throws IOException {
      BasicFileAttributes attributes;
      try {
        attributes = Files.readAttributes(destination, BasicFileAttributes.class, LinkOption.NOFOLLOW_LINKS);
      } catch (NoSuchFileException e) {
        return null;
      }
      if (attributes.isSymbolicLink()) {
        refuse(shown + ": a link is there, and the generator writes through none");
        return FOREIGN;
      }
      if (!attributes.isRegularFile()) {
        refuse(shown + ": something other than a file is there");
        return FOREIGN;
      }
      byte[] bytes = Files.readAllBytes(destination);
      String line = firstLine(bytes);
      if (!line.startsWith(Command.FIRST_LINE_START)) {
        refuse(shown + ": not written by " + Command.PROGRAM + " (its first line is not the generator's); it is never replaced. Move it"
            + " away, or generate into another directory");
        return FOREIGN;
      }
      Head.Read marker = Head.read(bytes);
      Header there = Header.existing(line, secondLine(bytes), marker, header.directoryName());
      if (there == null) {
        refuse(shown + ": its first line is not the command its package line and marker give (edited, or written for another"
            + " description or binding), so it is the author's file and is never replaced. Move it away, or generate into another directory");
        return FOREIGN;
      }
      if (header.sameFileAs(there)) {
        return bytes;
      }
      if (there.caller() != header.caller() && there.interfaceName().equals(header.interfaceName())) {
        refuse(shown + ": " + (there.caller() ? "a caller" : "a provider") + " binding of " + header.interfaceName()
            + " is there; a provider binding and a caller binding of one interface cannot share a directory");
      } else {
        refuse(shown + ": written by " + Command.PROGRAM + " from another description (" + there.path() + ") or for another interface ("
            + there.interfaceName() + "); it is not replaced");
      }
      return FOREIGN;
    }
  }
}
