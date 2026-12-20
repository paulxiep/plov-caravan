package caravan.rpc.generator;

import java.io.IOException;
import java.io.StringWriter;
import java.io.UncheckedIOException;
import java.net.MalformedURLException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import javax.tools.Diagnostic;
import javax.tools.DiagnosticCollector;
import javax.tools.JavaCompiler;
import javax.tools.JavaFileObject;
import javax.tools.StandardJavaFileManager;
import javax.tools.ToolProvider;

/**
 * The JDK's compiler, in process: sources compiled at {@code --release 17} with every lint
 * warning an error ({@code -Xlint:all -Werror}), as a strict author's build would compile a
 * generated file, against the runtime on the test class path. Every generated file among the sources
 * is then loaded, which runs its class initialization (the embedded description checked against
 * its marker), and its handle {@code WAGON} read: a file that compiles and does not load (in the
 * package {@code java}, say) fails here. {@link #compileOnly} leaves the loading out, for a file
 * meant not to load.
 */
final class Javac {
  private Javac() {}

  /** What a compilation gave: whether it succeeded (and every generated file loaded), its diagnostics, where its classes are, and the handles read. */
  record Result(boolean success, String diagnostics, Path classes, List<String> handles) {
    /** A class loader over the classes, with the test class path as parent. */
    URLClassLoader loader() {
      try {
        return new URLClassLoader(new URL[] {classes.toUri().toURL()}, Javac.class.getClassLoader());
      } catch (MalformedURLException e) {
        throw new IllegalStateException(e);
      }
    }
  }

  /** Compiles {@code sources} (path from the source root, such as {@code orders/Billing.java}, to text) into a new directory under {@code work}. */
  static Result compile(Path work, Map<String, String> sources) {
    return compile(work, sources, List.of());
  }

  static Result compile(Path work, Map<String, String> sources, List<Path> classPath) {
    Result compiled = compileOnly(work, sources, classPath);
    return compiled.success() ? load(compiled, sources) : compiled;
  }

  /** Compiles {@code sources} and loads nothing. */
  static Result compileOnly(Path work, Map<String, String> sources) {
    return compileOnly(work, sources, List.of());
  }

  /**
   * Loads every generated file of {@code sources} (one whose first line is the generator's) from
   * {@code compiled}, initializing it, and reads its {@code WAGON}.
   */
  static Result load(Result compiled, Map<String, String> sources) {
    List<String> handles = new ArrayList<>();
    StringBuilder failures = new StringBuilder();
    try (URLClassLoader loader = compiled.loader()) {
      for (Map.Entry<String, String> source : sources.entrySet()) {
        if (!source.getValue().startsWith(Command.FIRST_LINE_START)) {
          continue;
        }
        String name = source.getKey().substring(0, source.getKey().length() - ".java".length()).replace('/', '.');
        try {
          handles.add(String.valueOf(Class.forName(name, true, loader).getField("WAGON").get(null)));
        } catch (ReflectiveOperationException | LinkageError | RuntimeException e) {
          Throwable cause = e.getCause() == null ? e : e.getCause();
          failures.append("load: ").append(name).append(": ").append(e).append(cause == e ? "" : " caused by " + cause).append('\n');
        }
      }
    } catch (IOException e) {
      throw new UncheckedIOException(e);
    }
    boolean loaded = failures.length() == 0;
    return new Result(loaded, compiled.diagnostics() + failures, compiled.classes(), List.copyOf(handles));
  }

  static Result compileOnly(Path work, Map<String, String> sources, List<Path> classPath) {
    try {
      Path src = Files.createTempDirectory(work, "src");
      Path classes = Files.createTempDirectory(work, "classes");
      List<Path> files = new ArrayList<>();
      for (Map.Entry<String, String> source : sources.entrySet()) {
        Path file = src.resolve(source.getKey());
        Files.createDirectories(file.getParent());
        Files.writeString(file, source.getValue(), StandardCharsets.UTF_8);
        files.add(file);
      }
      JavaCompiler compiler = ToolProvider.getSystemJavaCompiler();
      DiagnosticCollector<JavaFileObject> collector = new DiagnosticCollector<>();
      StringBuilder cp = new StringBuilder(System.getProperty("java.class.path"));
      for (Path extra : classPath) {
        cp.append(java.io.File.pathSeparator).append(extra);
      }
      List<String> options = List.of(
          "--release", "17", "-Xlint:all", "-Werror", "-encoding", "UTF-8", "-implicit:none",
          "-classpath", cp.toString(), "-d", classes.toString());
      StringWriter out = new StringWriter();
      try (StandardJavaFileManager manager = compiler.getStandardFileManager(collector, Locale.ROOT, StandardCharsets.UTF_8)) {
        boolean ok = compiler.getTask(out, manager, collector, options, null, manager.getJavaFileObjectsFromPaths(files)).call();
        StringBuilder text = new StringBuilder(out.toString());
        for (Diagnostic<? extends JavaFileObject> d : collector.getDiagnostics()) {
          String where = d.getSource() == null ? "" : src.relativize(Path.of(d.getSource().toUri())) + ":" + d.getLineNumber() + ": ";
          text.append(d.getKind()).append(": ").append(where).append(d.getMessage(Locale.ROOT)).append('\n');
        }
        return new Result(ok, text.toString(), classes, List.of());
      }
    } catch (IOException e) {
      throw new UncheckedIOException(e);
    }
  }
}
