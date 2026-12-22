package caravan.rpc.internal.process;

import java.lang.reflect.InvocationHandler;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Proxy;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Objects;
import java.util.Set;

/**
 * Handlers for the stop signals, {@code TERM} and {@code INT}, through {@code sun.misc.Signal},
 * reached by reflection only, so the runtime compiles and loads with no reference to it
 * ({@code wire/startup-v2.md} §9.1). {@code sun.misc.Signal} is in the {@code jdk.unsupported}
 * module, which every ordinary JDK and JRE has. Three launches cannot have a handler for {@code TERM}:
 * one under {@code java -Xrs} (the JVM is told to leave the signals alone, and installing a handler
 * throws), a run-time image without {@code jdk.unsupported} (the class is not there), and one whose
 * launcher had {@code TERM} ignored (the JVM keeps it so and installs nothing: it answers {@code
 * SIG_IGN}). Each gives {@link Unavailable}, which a standalone server turns into the refusal {@code
 * signals-unavailable}.
 *
 * <p>{@code INT} ignored by the launcher is no such case. A shell without job control ignores it for
 * what it starts in the background, {@code java … &}, which is an ordinary launch: the launcher keeps
 * {@code INT} from the process, so it is never delivered, and {@code TERM} stops the process as ever.
 *
 * <p>Installing starts no thread and opens nothing. The JVM runs each delivered signal's handler on
 * a thread of its own, so a handler that blocks does not keep a second signal from being handled.
 * The handlers that were there before are kept and put back by {@link #restore()}; when installing
 * fails part way, the one already installed is put back before {@link Unavailable} is thrown.
 * A signal delivered just before that, whose handler here runs only afterwards, can be handed on
 * with {@link #raise(String)}.
 */
public final class StopSignals {
  /** What a delivered stop signal is handed to: its name ({@code TERM}, {@code INT}) and number. */
  @FunctionalInterface
  public interface Handler {
    void stop(String name, int number);
  }

  /** The stop signals cannot be handled in this JVM. Its message is for a log, never for the refusal line. */
  public static final class Unavailable extends Exception {
    private static final long serialVersionUID = 1L;

    Unavailable(String message, Throwable cause) {
      super(message, cause);
    }
  }

  /** The stop signals, in the order they are installed. */
  static final List<String> NAMES = List.of("TERM", "INT");

  private record Installed(String name, Object signal, Object previous) {}

  private final Method handle;
  private final Method raise;
  private final List<Installed> installed;
  private final Set<String> raised = new HashSet<>();
  private boolean restored;

  private StopSignals(Method handle, Method raise, List<Installed> installed) {
    this.handle = handle;
    this.raise = raise;
    this.installed = installed;
  }

  /**
   * Installs {@code handler} for {@code TERM} and {@code INT}.
   *
   * @throws Unavailable when either cannot be installed; nothing is left installed then, nor after an error
   */
  public static StopSignals install(Handler handler) throws Unavailable {
    return install(handler, NAMES);
  }

  /** Installs {@code handler} for {@code names}, in order: for tests, which make a later one fail. */
  static StopSignals install(Handler handler, List<String> names) throws Unavailable {
    Objects.requireNonNull(handler, "handler");
    Class<?> signalClass;
    Class<?> handlerClass;
    Method handle;
    Method raise;
    Method number;
    Object ignored;
    java.lang.reflect.Constructor<?> make;
    try {
      signalClass = Class.forName("sun.misc.Signal");
      handlerClass = Class.forName("sun.misc.SignalHandler");
      handle = signalClass.getMethod("handle", signalClass, handlerClass);
      raise = signalClass.getMethod("raise", signalClass);
      number = signalClass.getMethod("getNumber");
      make = signalClass.getConstructor(String.class);
      ignored = handlerClass.getField("SIG_IGN").get(null);
    } catch (ReflectiveOperationException | LinkageError | SecurityException e) {
      throw new Unavailable("sun.misc.Signal cannot be reached: " + e, e);
    }
    List<Installed> done = new ArrayList<>();
    StopSignals signals = new StopSignals(handle, raise, done);
    try {
      for (String name : names) {
        Object signal = make.newInstance(name);
        int n = (Integer) number.invoke(signal);
        Object proxy = Proxy.newProxyInstance(handlerClass.getClassLoader(), new Class<?>[] {handlerClass}, new Delivery(name, n, handler));
        Object previous = handle.invoke(null, signal, proxy);
        done.add(new Installed(name, signal, previous));
        if (previous == ignored && !name.equals("INT")) {
          signals.restore();
          throw new Unavailable(name + " is ignored in this process, and the JVM keeps it so", null);
        }
      }
    } catch (InvocationTargetException e) {
      signals.restore();
      Throwable cause = e.getCause() == null ? e : e.getCause();
      throw new Unavailable("a stop-signal handler cannot be installed: " + cause, cause);
    } catch (ReflectiveOperationException | RuntimeException | LinkageError e) {
      signals.restore();
      throw new Unavailable("a stop-signal handler cannot be installed: " + e, e);
    } catch (Error e) {
      signals.restore();
      throw e;
    }
    return signals;
  }

  /** Puts back the handlers that were there before, in the reverse order; does nothing the second time. */
  public synchronized void restore() {
    if (restored) {
      return;
    }
    restored = true;
    for (int i = installed.size() - 1; i >= 0; i--) {
      Installed one = installed.get(i);
      try {
        handle.invoke(null, one.signal(), one.previous());
      } catch (ReflectiveOperationException | RuntimeException e) {
        // The signal was handled a moment ago, so this cannot fail in practice; there is nothing
        // better to put back.
      }
    }
  }

  /**
   * Raises the signal {@code name} for whatever handles it now, after {@link #restore()}. Each signal is
   * raised once at most: several of one kind on their way at once are one, as they are to the
   * operating system, and an application's handler that passes every signal on to this one's does
   * not get it back without end.
   */
  void raise(String name) {
    Object signal = null;
    synchronized (this) {
      for (Installed one : installed) {
        if (one.name().equals(name) && raised.add(name)) {
          signal = one.signal();
        }
      }
    }
    if (signal != null) {
      try {
        raise.invoke(null, signal);
      } catch (ReflectiveOperationException | RuntimeException e) {
        // The operating system ignores this signal now, and so does the process.
      }
    }
  }

  /** The handler object the JVM calls: {@code sun.misc.SignalHandler.handle(Signal)}. */
  private static final class Delivery implements InvocationHandler {
    private final String name;
    private final int number;
    private final Handler handler;

    Delivery(String name, int number, Handler handler) {
      this.name = name;
      this.number = number;
      this.handler = handler;
    }

    @Override
    public Object invoke(Object proxy, Method method, Object[] args) {
      switch (method.getName()) {
        case "handle":
          handler.stop(name, number);
          return null;
        case "hashCode":
          return System.identityHashCode(proxy);
        case "equals":
          return proxy == args[0];
        case "toString":
          return "caravan-rpc stop handler for SIG" + name;
        default:
          return null;
      }
    }
  }
}
