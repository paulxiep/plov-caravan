package caravan.rpc;

import java.io.File;
import java.net.MalformedURLException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * A system class loader for a child JVM that loads each class of the class path {@link #DELAY_MS}
 * late, as a cold class path on a slow disk or a network mount does: {@code
 * -Djava.system.class.loader=caravan.rpc.SlowClassPath}. It defines the class path's classes itself
 * (the JDK's come from the platform loader at their own speed), so every class the SDK loads on its
 * first call pays the delay, on the thread that loads it.
 */
public final class SlowClassPath extends URLClassLoader {
  /** How late each class of the class path is defined. */
  public static final long DELAY_MS = 25;

  static {
    registerAsParallelCapable();
  }

  /** The classes defined so far. */
  public static final AtomicInteger DEFINED = new AtomicInteger();

  /**
   * As the JVM calls it for {@code java.system.class.loader}.
   *
   * @param ignored the JDK's application class loader, which this loader replaces
   */
  public SlowClassPath(ClassLoader ignored) {
    super(urls(), ClassLoader.getPlatformClassLoader());
  }

  private static URL[] urls() {
    List<URL> out = new ArrayList<>();
    for (String entry : System.getProperty("java.class.path").split(File.pathSeparator)) {
      if (entry.isEmpty()) {
        continue;
      }
      try {
        out.add(Path.of(entry).toUri().toURL());
      } catch (MalformedURLException e) {
        throw new IllegalStateException(entry, e);
      }
    }
    return out.toArray(new URL[0]);
  }

  @Override
  protected Class<?> findClass(String name) throws ClassNotFoundException {
    try {
      Thread.sleep(DELAY_MS);
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
    }
    Class<?> found = super.findClass(name);
    DEFINED.incrementAndGet();
    return found;
  }
}
