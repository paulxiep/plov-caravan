package caravan.rpc;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.TimeUnit;
import java.util.function.Predicate;

/**
 * A fresh JVM of the build's JDK, started directly (no shell) with exactly the environment given
 * plus {@code PATH}, the test class path, and the options given; its standard output and error
 * kept line by line; signals sent with the shell's {@code kill}. What the process tests of the lifecycle run.
 */
final class ChildJvm implements AutoCloseable {
  final Process process;
  final List<String> out = new CopyOnWriteArrayList<>();
  final List<String> err = new CopyOnWriteArrayList<>();
  final long started = System.nanoTime();
  private final Thread outReader;
  private final Thread errReader;

  /** {@code java <options> -cp <test class path> <main> <args>}, with {@code env} and {@code PATH} only. */
  static ChildJvm start(List<String> options, Class<?> main, List<String> args, Map<String, String> env) throws IOException {
    List<String> command = new ArrayList<>();
    command.add(Path.of(System.getProperty("java.home"), "bin", "java").toString());
    command.addAll(options);
    command.add("-cp");
    command.add(System.getProperty("java.class.path"));
    command.add(main.getName());
    command.addAll(args);
    return start(command, env);
  }

  /** {@code command} as given, with {@code env} and {@code PATH} only. */
  static ChildJvm start(List<String> command, Map<String, String> env) throws IOException {
    ProcessBuilder builder = new ProcessBuilder(command);
    builder.environment().clear();
    String path = System.getenv("PATH");
    if (path != null) {
      builder.environment().put("PATH", path);
    }
    builder.environment().putAll(env);
    return new ChildJvm(builder.start());
  }

  private ChildJvm(Process process) {
    this.process = process;
    this.outReader = reader(process.getInputStream(), out, "out");
    this.errReader = reader(process.getErrorStream(), err, "err");
  }

  private static Thread reader(InputStream stream, List<String> lines, String name) {
    Thread thread = new Thread(() -> {
      try (BufferedReader in = new BufferedReader(new InputStreamReader(stream, StandardCharsets.UTF_8))) {
        for (String line = in.readLine(); line != null; line = in.readLine()) {
          lines.add(line);
        }
      } catch (IOException e) {
        lines.add("reader failed: " + e);
      }
    }, "child-" + name);
    thread.setDaemon(true);
    thread.start();
    return thread;
  }

  /** Milliseconds since the child was started. */
  long elapsed() {
    return TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - started);
  }

  /** Waits up to {@code seconds} for a standard-output line matching {@code wanted}, and returns it. */
  String await(Predicate<String> wanted, int seconds) throws InterruptedException {
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(seconds);
    while (System.nanoTime() < until) {
      for (String line : out) {
        if (wanted.test(line)) {
          return line;
        }
      }
      if (!process.isAlive() && !outReader.isAlive()) {
        break;
      }
      Thread.sleep(5);
    }
    throw new AssertionError("no matching line within " + seconds + " s; out=" + out + " err=" + err);
  }

  /** Writes {@code line} to the child's standard input. */
  void send(String line) throws IOException {
    OutputStream in = process.getOutputStream();
    in.write((line + "\n").getBytes(StandardCharsets.UTF_8));
    in.flush();
  }

  /** Sends {@code signal} ({@code TERM}, {@code INT}) with {@code kill}. */
  void signal(String signal) throws IOException, InterruptedException {
    // The shell's own kill, so no separate program is needed.
    Process kill = new ProcessBuilder("sh", "-c", "kill -s " + signal + " " + process.pid()).redirectErrorStream(true).start();
    if (kill.waitFor() != 0) {
      throw new AssertionError("kill -s " + signal + " failed: " + new String(kill.getInputStream().readAllBytes(), StandardCharsets.UTF_8));
    }
  }

  /** Waits up to {@code seconds} for the child to end and returns its status ({@code 128 + n} when killed by signal {@code n}). */
  int exit(int seconds) throws InterruptedException {
    if (!process.waitFor(seconds, TimeUnit.SECONDS)) {
      process.destroyForcibly();
      throw new AssertionError("the child did not end within " + seconds + " s; out=" + out + " err=" + err);
    }
    outReader.join(5000);
    errReader.join(5000);
    return process.exitValue();
  }

  @Override
  public void close() {
    process.destroyForcibly();
  }
}
