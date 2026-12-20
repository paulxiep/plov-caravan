package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * The program as an author runs it: a command line given to the POSIX shell {@code /bin/sh}, which
 * finds {@code caravan-rpc-generator} on its path (a script that starts this JVM's {@code java} on
 * the test class path) and expands, splits and unquotes the words itself. There is no fallback: a
 * system without {@code /bin/sh} fails the test that needs it.
 */
final class Shell {
  private Shell() {}

  static final Path SH = Path.of("/bin/sh");

  /** What a command gave: its status and what it wrote to standard error. */
  record Run(int status, String said) {}

  /** A directory holding the {@code caravan-rpc-generator} script, made under {@code work}. */
  static Path bin(Path work) throws IOException {
    assertTrue(Files.isExecutable(SH), "these tests run the generator through a POSIX shell, and " + SH + " is not here");
    Path bin = Files.createDirectories(work.resolve("bin"));
    Path script = bin.resolve(Command.PROGRAM);
    String java = ProcessHandle.current().info().command().orElseThrow();
    Files.writeString(script, "#!/bin/sh\nexec '" + java + "' -cp '" + System.getProperty("java.class.path") + "' " + Main.class.getName()
        + " \"$@\"\n", StandardCharsets.UTF_8);
    assertTrue(script.toFile().setExecutable(true), "the script cannot be made executable");
    return bin;
  }

  /**
   * Runs {@code command} with {@code sh -c} in {@code directory}, with {@code bin} first on the
   * path and {@code env} added to the environment (a variable set there shows any word the shell
   * would expand).
   */
  static Run run(Path bin, Path directory, String command, Map<String, String> env) throws IOException, InterruptedException {
    ProcessBuilder builder = new ProcessBuilder(List.of(SH.toString(), "-c", command)).directory(directory.toFile())
        .redirectOutput(ProcessBuilder.Redirect.DISCARD);
    builder.environment().put("PATH", bin + ":" + builder.environment().getOrDefault("PATH", "/usr/bin:/bin"));
    builder.environment().putAll(env);
    Process p = builder.start();
    String said = new String(p.getErrorStream().readAllBytes(), StandardCharsets.UTF_8);
    int status = p.waitFor();
    System.out.println("sh in " + directory.getFileName() + ": " + command + " -> " + status + (said.isEmpty() ? "" : " | " + said.trim().replace("\n", " | ")));
    return new Run(status, said);
  }

  /** The command a generated file's first line states. */
  static String firstLineCommand(Path file) throws IOException {
    String text = Files.readString(file, StandardCharsets.UTF_8);
    String line = text.substring(0, text.indexOf('\n'));
    assertTrue(line.startsWith(Command.FIRST_LINE_START), line);
    return line.substring(Command.FIRST_LINE_START.length());
  }

  /** The command a diagnostic suggests, between backquotes after {@code run}. */
  static String suggested(String said) {
    Matcher m = Pattern.compile("run `([^`]*)`").matcher(said);
    assertTrue(m.find(), said);
    return m.group(1);
  }
}
