package caravan.rpc;

import static caravan.rpc.LifecycleMain.await;
import static caravan.rpc.LifecycleMain.emit;

import fixtures.conformance.Conformance;
import java.io.OutputStream;
import java.io.PrintStream;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Proxy;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.CountDownLatch;

/**
 * The process {@link SilentFailureProcessTest} starts: an application under {@code main+serve:} on the
 * port given, whose exceptions do not answer when they are asked something, or whose standard error
 * takes nothing. It writes one line per event.
 *
 * <pre>
 * callback PORT       a stop callback fails with an exception that never gives its message; another follows
 * main PORT           main fails with one, on the word throw, and so decides the stop
 * waited PORT         main asks to be waited for, and fails with one once it is interrupted
 * waited-cause PORT   the same, with an exception that never gives its cause
 * outcome PORT        main fails with an exception that gives its cause on the word answer; a call is held
 *                     until release-held; each delivered TERM is written down once the SDK has had it
 * flood PORT N        standard error takes nothing, and N calls fail, each with an exception of 100 KB
 * </pre>
 */
public final class SilentFailureMain {
  private SilentFailureMain() {}

  /** An exception that does not answer one question until {@code word} is said, which may be never. */
  private static final class Silent extends IllegalStateException {
    private static final long serialVersionUID = 1L;
    private final String question;
    private final String word;

    Silent(String question, String word) {
      super("silent");
      this.question = question;
      this.word = word;
    }

    private void ask(String asked) {
      if (asked.equals(question)) {
        emit("asked for its " + asked);
        while (true) {
          try {
            await(word);
            return;
          } catch (InterruptedException e) {
            // It stays silent.
          }
        }
      }
    }

    @Override
    public String getMessage() {
      ask("message");
      return super.getMessage();
    }

    @Override
    public Throwable getCause() {
      ask("cause");
      return null;
    }
  }

  /** Fails every {@code ping} with an exception that has a lot of state, and holds {@code async_echo} until {@code release-held}. */
  private static final class Provider extends ConformanceProvider {
    Provider() {
      super(null);
    }

    @Override
    public CompletionStage<Void> ping(CallContext ctx, Conformance.PingInput args) {
      return CompletableFuture.failedFuture(new Exception("undeclared") {
        private static final long serialVersionUID = 1L;
        private final byte[] state = new byte[100_000];

        @Override
        public String toString() {
          return "an exception with " + state.length + " bytes of state";
        }
      });
    }

    @Override
    public CompletionStage<String> asyncEcho(CallContext ctx, Conformance.AsyncEchoInput args) {
      emit("admitted");
      return CompletableFuture.supplyAsync(() -> {
        try {
          await("release-held");
        } catch (InterruptedException e) {
          throw new AssertionError(e);
        }
        return args.text();
      });
    }
  }

  private static void untilInterrupted() {
    try {
      new CountDownLatch(1).await();
    } catch (InterruptedException e) {
      emit("interrupted");
    }
  }

  /** Puts a handler for {@code TERM} before the SDK's: it hands the signal to that, and then writes it down. */
  private static void writeDownTerm() throws Exception {
    Class<?> signalClass = Class.forName("sun.misc.Signal");
    Class<?> handlerClass = Class.forName("sun.misc.SignalHandler");
    Method handle = signalClass.getMethod("handle", signalClass, handlerClass);
    Method deliver = handlerClass.getMethod("handle", signalClass);
    Object term = signalClass.getConstructor(String.class).newInstance("TERM");
    CompletableFuture<Object> sdk = new CompletableFuture<>();
    Object first = Proxy.newProxyInstance(SilentFailureMain.class.getClassLoader(), new Class<?>[] {handlerClass}, (proxy, method, args) -> {
      if (!method.getName().equals("handle")) {
        return method.getName().equals("hashCode") ? (Object) System.identityHashCode(proxy) : method.getName().equals("equals") ? (Object) (proxy == args[0]) : "writes TERM down";
      }
      try {
        deliver.invoke(sdk.join(), args);
      } catch (InvocationTargetException e) {
        throw e.getCause();
      }
      emit("TERM delivered");
      return null;
    });
    sdk.complete(handle.invoke(null, term, first));
  }

  private static String request(String method, String body) {
    return "POST /_caravan/rpc/Conformance/" + method + " HTTP/1.1\r\nHost: a\r\nX-Caravan-Rpc-Version: 2\r\nX-Caravan-Rpc-Interface: " + Conformance.WAGON.identity()
        + "\r\nAuthorization: Bearer " + ChildServer.TOKEN + "\r\nContent-Type: application/json\r\nContent-Length: " + body.length() + "\r\n\r\n" + body;
  }

  /** Makes {@code times} failing calls over one connection: how many were answered as a provider's failure is. */
  private static int failingCalls(int port, int times) throws Exception {
    int answered = 0;
    byte[] request = request("ping", "{\"args\":{}}").getBytes(StandardCharsets.US_ASCII);
    try (Socket socket = new Socket("127.0.0.1", port)) {
      socket.setTcpNoDelay(true);
      socket.setSoTimeout(20_000);
      byte[] answer = new byte[4096]; // more than an answer here, which is written in one piece
      for (int i = 0; i < times; i++) {
        socket.getOutputStream().write(request);
        int read = socket.getInputStream().read(answer);
        if (read < 12 || !new String(answer, 0, read, StandardCharsets.US_ASCII).contains("undeclared")) {
          return answered;
        }
        answered++;
      }
    }
    return answered;
  }

  private static Object main(MainContext context, String mode, ServingHandle server, String[] argv) throws Exception {
    switch (mode) {
      case "callback":
        context.waitForMain();
        context.onStop(() -> {
          throw new Silent("message", "never");
        });
        context.onStop(() -> emit("next callback"));
        emit("running");
        untilInterrupted();
        return null;
      case "main":
        emit("running");
        await("throw");
        throw new Silent("message", "never");
      case "waited":
      case "waited-cause":
        context.waitForMain();
        emit("running");
        untilInterrupted();
        throw new Silent(mode.equals("waited") ? "message" : "cause", "never");
      case "outcome": {
        while (!server.ready()) {
          Thread.sleep(1);
        }
        writeDownTerm();
        Socket held = new Socket("127.0.0.1", server.port());
        held.getOutputStream().write(request("async_echo", "{\"args\":{\"text\":\"held\"}}").getBytes(StandardCharsets.US_ASCII));
        context.onStop(() -> emit("callback draining=" + server.draining()));
        emit("running");
        await("throw");
        throw new Silent("cause", "answer");
      }
      case "flood":
        System.setErr(new PrintStream(new OutputStream() {
          @Override
          public void write(int b) {
            while (true) {
              try {
                await("never");
              } catch (InterruptedException e) {
                // It goes on taking nothing.
              }
            }
          }
        }));
        while (!server.ready()) {
          Thread.sleep(1);
        }
        emit("answered " + failingCalls(server.port(), Integer.parseInt(argv[2])));
        untilInterrupted();
        return null;
      default:
        throw new IllegalArgumentException(mode);
    }
  }

  public static void main(String[] argv) throws Exception {
    LifecycleMain.readControls();
    Caravan rpc = Caravan.create(ChildServer.serving("main+serve:", Integer.parseInt(argv[1])));
    rpc.provide(Conformance.WAGON, new Provider());
    CompletableFuture<ServingHandle> bound = new CompletableFuture<>();
    rpc.run(context -> main(context, argv[0], bound.get(), argv), RunOptions.defaults().withBeforeReady(bound::complete));
  }
}
