package caravan.rpc;

import static caravan.rpc.LifecycleMain.await;
import static caravan.rpc.LifecycleMain.emit;

import fixtures.conformance.Conformance;
import java.io.IOException;
import java.io.OutputStream;
import java.io.PrintStream;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Callable;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.CountDownLatch;

/**
 * The process {@link StopStateProcessTest} starts: several servers, runs or start-ups in one
 * process. The first argument names the case; {@code PORT…} are ports the test found free.
 *
 * <pre>
 * again PORT PORT        a run whose hook fails, then another run, beside a server in code
 * two-runs PORT PORT     two runs at once, each with its server and main; the first asks to be waited for
 * stopping PORT PORT N   main asks stopping() without pause while N idle connections are open to another
 *                        server, and calls both servers the moment it is true
 * rebind PORT N          N failed starts, each followed at once by a bind of the port, in code and by run
 * cycle PORT             a provider fails with causes that go round, then with a plain failure
 * stuck PORT PORT PORT   three runtimes with a report each, and a standard error that takes nothing
 * stuck-log PORT         standard error takes nothing; a stop callback throws, then main
 * throwing-log PORT      the same, with a standard error that throws
 * closed-report PORT PORT  a report of a server that is closed before the stop, on a slow standard error
 * speechless PORT HOW    main throws an exception that cannot give its cause, or its text
 * waiter PORT            a stop callback attaches an action that never returns to the end of a server that
 *                        still has a call to answer
 * cleaning PORT          run on a daemon thread fails to start, and main is still cleaning up
 * no-thread PORT         no thread can be started to keep the JVM
 * last-thread PORT HOW   from then on no thread that takes its starter's values can be made; main returns or throws,
 *                        or the only server is drained from code
 * daemon PORT            main, on a daemon thread, throws with its server closed and nothing else to keep the JVM,
 *                        where making a thread takes a while
 * </pre>
 */
public final class StopStateMain {
  /** A call of {@code async_echo("held")} was admitted: it is answered after {@code release-held}. */
  private static final CountDownLatch HELD = new CountDownLatch(1);

  private StopStateMain() {}

  private static final class Provider extends ConformanceProvider {
    Provider() {
      super(null);
    }

    @Override
    public CompletionStage<String> asyncEcho(CallContext ctx, Conformance.AsyncEchoInput args) {
      if (args.text().equals("held")) {
        HELD.countDown();
        return CompletableFuture.supplyAsync(() -> {
          try {
            await("release-held");
          } catch (InterruptedException e) {
            throw new AssertionError(e);
          }
          return "held";
        });
      }
      Exception failure = new IllegalStateException("failed: " + args.text());
      if (args.text().equals("cycle")) {
        Exception first = new Exception("first of the cycle");
        Exception second = new Exception("second of the cycle", first);
        first.initCause(second);
        failure.initCause(first);
      }
      return CompletableFuture.failedFuture(failure);
    }
  }

  private static Caravan runtime(Map<String, String> settings) {
    Caravan rpc = Caravan.create(settings);
    rpc.provide(Conformance.WAGON, new Provider());
    return rpc;
  }

  private static ServeOptions at(String port) {
    return ServeOptions.defaults().withWagons(Conformance.WAGON).withHost("127.0.0.1").withPort(Integer.parseInt(port));
  }

  private static ServingHandle inCode(String port) {
    return runtime(Map.of("CARAVAN_RPC_TOKEN_CONFORMANCE", ChildServer.TOKEN)).serve(at(port));
  }

  private static Caravan role(String port) {
    return runtime(ChildServer.serving("main+serve:", Integer.parseInt(port)));
  }

  /** Waits until {@code main} is interrupted. */
  private static void untilInterrupted(String name) {
    try {
      new CountDownLatch(1).await();
    } catch (InterruptedException e) {
      emit(name + " interrupted");
    }
  }

  // ----- one connection, several requests -----

  private static Socket open(String port) throws IOException {
    Socket socket = new Socket("127.0.0.1", Integer.parseInt(port));
    socket.setTcpNoDelay(true);
    socket.setSoTimeout(20_000);
    return socket;
  }

  /** Calls {@code method} over {@code socket}: the answer's status, or {@code closed}. */
  private static String call(Socket socket, String method, String args) {
    String body = "{\"args\":" + args + "}";
    String head = "POST /_caravan/rpc/Conformance/" + method + " HTTP/1.1\r\nHost: a\r\nX-Caravan-Rpc-Version: 2\r\nX-Caravan-Rpc-Interface: "
        + Conformance.WAGON.identity() + "\r\nAuthorization: Bearer " + ChildServer.TOKEN + "\r\nContent-Type: application/json\r\nContent-Length: " + body.length()
        + "\r\n\r\n";
    try {
      socket.getOutputStream().write((head + body).getBytes(StandardCharsets.US_ASCII));
      byte[] answer = new byte[4096]; // more than an answer here, which is written in one piece
      int read = socket.getInputStream().read(answer);
      return read < 12 ? "closed" : new String(answer, 9, 3, StandardCharsets.US_ASCII);
    } catch (IOException e) {
      return "closed";
    }
  }

  private static void echo(String port, String text) throws IOException {
    try (Socket socket = open(port)) {
      emit("answered " + text + " " + call(socket, "async_echo", "{\"text\":\"" + text + "\"}"));
    }
  }

  // ----- the cases -----

  private static void again(String port, String beside) throws Exception {
    inCode(beside);
    Caravan rpc = role(port);
    CountDownLatch asked = new CountDownLatch(1);
    try {
      rpc.run(context -> {
        context.waitForMain();
        context.onStop(() -> emit("callback of the first run"));
        asked.countDown();
        untilInterrupted("first");
        return null;
      }, RunOptions.defaults().withBeforeReady(server -> {
        asked.await();
        throw new IllegalStateException("not up yet");
      }));
    } catch (IllegalStateException e) {
      emit("first run threw " + e.getMessage());
    }
    rpc.run(context -> {
      context.onStop(() -> emit("callback of the second run"));
      emit("second running");
      untilInterrupted("second");
      new CountDownLatch(1).await(); // it never returns, and nobody asked to wait for it
      return null;
    });
  }

  private static void twoRuns(String first, String second) {
    CountDownLatch bothRunning = new CountDownLatch(2);
    for (String port : List.of(first, second)) {
      String name = port.equals(first) ? "first" : "second";
      new Thread(() -> {
        try {
          role(port).run(context -> {
            if (name.equals("first")) {
              context.waitForMain();
            }
            context.onStop(() -> emit("callback of the " + name + " run"));
            bothRunning.countDown();
            bothRunning.await();
            emit(name + " running");
            untilInterrupted(name);
            if (name.equals("first")) {
              await("main-return");
              emit("first finished");
            } else {
              new CountDownLatch(1).await();
            }
            return null;
          });
        } catch (Exception e) {
          emit(name + " threw " + e);
        }
      }, name).start();
    }
  }

  private static void stopping(String port, String beside, int idle) throws Exception {
    inCode(beside);
    List<Socket> open = new ArrayList<>();
    for (int i = 0; i < idle; i++) {
      Socket socket = open(beside);
      if (!call(socket, "ping", "{}").equals("200")) {
        throw new IllegalStateException("not served");
      }
      open.add(socket);
    }
    CompletableFuture<ServingHandle> bound = new CompletableFuture<>();
    role(port).run(context -> {
      context.waitForMain();
      while (!bound.get().ready()) {
        Thread.sleep(1);
      }
      List<Socket> calls = new ArrayList<>();
      List<String> before = new ArrayList<>();
      for (String each : List.of(port, beside)) {
        Socket socket = open(each);
        before.add(call(socket, "ping", "{}"));
        calls.add(socket);
      }
      emit("answers before " + before);
      while (!context.stopping()) {
        Thread.onSpinWait();
      }
      // An idle connection may be closed by the drain, or its call refused: never served.
      List<String> answers = new ArrayList<>();
      for (Socket socket : calls) {
        answers.add(call(socket, "ping", "{}"));
      }
      emit("answers once stopping " + answers);
      return null;
    }, RunOptions.defaults().withBeforeReady(bound::complete));
  }

  private static void rebind(String port, int times) {
    int inCode = 0;
    int byRun = 0;
    for (int i = 0; i < times; i++) {
      try {
        runtime(Map.of("CARAVAN_RPC_AUTH", "none")).serve(at(port).withBeforeReady(StopStateMain::failing));
      } catch (RuntimeException expected) {
        inCode += free(port);
      }
      try {
        role(port).run(context -> {
          try {
            new CountDownLatch(1).await();
          } catch (InterruptedException e) {
            // Its server failed to start.
          }
          return null;
        }, RunOptions.defaults().withBeforeReady(StopStateMain::failing));
      } catch (Exception expected) {
        byRun += free(port);
      }
    }
    emit("free at once: in code " + inCode + ", by run " + byRun + " of " + times);
    System.exit(0);
  }

  private static void failing(ServingHandle server) {
    throw new IllegalStateException("not up yet");
  }

  private static int free(String port) {
    try (ServerSocket socket = new ServerSocket()) {
      socket.bind(new InetSocketAddress("127.0.0.1", Integer.parseInt(port)));
      return 1;
    } catch (IOException e) {
      return 0;
    }
  }

  /** Standard error from now on: each print does {@code first}, and then writes. */
  private static void standardError(Runnable first) {
    System.setErr(new PrintStream(System.err, true) {
      @Override
      public void print(String text) {
        first.run();
        super.print(text);
      }

      @Override
      public void print(Object text) {
        print(String.valueOf(text));
      }
    });
  }

  private static void never() {
    while (true) {
      try {
        new CountDownLatch(1).await();
      } catch (InterruptedException e) {
        // It goes on waiting.
      }
    }
  }

  private static void stuck(List<String> ports) throws Exception {
    System.setErr(new PrintStream(new OutputStream() {
      @Override
      public void write(int b) {
        never();
      }
    }));
    for (String port : ports) {
      inCode(port);
      echo(port, "report");
    }
    emit("stuck");
  }

  /** A stop callback throws, then main: both are logged, on a standard error that does {@code first} at each print. */
  private static void logged(String port, Runnable first) throws Exception {
    standardError(first);
    role(port).run(context -> {
      context.waitForMain();
      context.onStop(() -> {
        throw new IllegalStateException("the callback failed");
      });
      emit("running");
      untilInterrupted("main");
      throw new IllegalStateException("clean-up failed");
    });
  }

  private static void closedReport(String port, String beside) throws Exception {
    standardError(() -> {
      try {
        Thread.sleep(400);
      } catch (InterruptedException e) {
        throw new AssertionError(e);
      }
    });
    ServingHandle other = inCode(beside);
    echo(beside, "plain");
    other.close();
    other.closed().join();
    role(port).run(context -> null);
  }

  /** Says nothing of itself when it is asked. */
  private static final class Speechless extends Exception {
    private static final long serialVersionUID = 1L;
    private final String how;

    Speechless(String how) {
      super("speechless");
      this.how = how;
    }

    @Override
    public synchronized Throwable getCause() {
      if (how.equals("cause")) {
        throw new IllegalStateException("no cause");
      }
      return super.getCause();
    }

    @Override
    public String toString() {
      if (how.equals("text")) {
        throw new IllegalStateException("no text");
      }
      return super.toString();
    }
  }

  private static void waiter(String port) throws Exception {
    CompletableFuture<ServingHandle> bound = new CompletableFuture<>();
    role(port).run(context -> {
      ServingHandle server = bound.get();
      new Thread(() -> {
        try {
          echo(port, "held");
        } catch (IOException e) {
          emit("the held call failed " + e);
        }
      }).start();
      HELD.await(); // so the server is still draining when the callback runs
      context.onStop(() -> {
        for (int i = 0; i < 3; i++) {
          server.closed().thenRun(StopStateMain::never);
        }
        emit("attached");
      });
      emit("running");
      untilInterrupted("main");
      return null;
    }, RunOptions.defaults().withBeforeReady(bound::complete));
  }

  private static void cleaning(String port) {
    Thread application = new Thread(() -> {
      try {
        role(port).run(context -> {
          untilInterrupted("main");
          await("go-on");
          emit("cleaned up");
          return null;
        }, RunOptions.defaults().withBeforeReady(StopStateMain::failing));
      } catch (Exception e) {
        emit("run threw " + e.getMessage());
      }
    });
    application.setDaemon(true);
    application.start();
    try {
      // The server keeps the JVM from its bind on, before main is interrupted.
      await("main-may-go");
    } catch (InterruptedException e) {
      throw new AssertionError(e);
    }
  }

  private static void noThread(String port) throws Exception {
    Caravan rpc = runtime(Map.of("CARAVAN_RPC_AUTH", "none"));
    Lifecycle lifecycle = new Lifecycle(rpc, thread -> {
      throw new OutOfMemoryError("unable to create native thread");
    });
    Map<String, String> settings = Map.of("CARAVAN_RPC_ROLE", "main+serve:Conformance", "CARAVAN_RPC_AUTH", "none", "CARAVAN_RPC_BIND_ADDR", "127.0.0.1:" + port);
    Lifecycle beside = new Lifecycle(runtime(settings), thread -> {
      if (thread.getName().equals("caravan-rpc-before-ready")) {
        throw new OutOfMemoryError("unable to create native thread");
      }
      thread.start();
    });
    for (Callable<?> start : List.<Callable<?>>of(() -> lifecycle.serve(at(port)), () -> beside.run(context -> null, RunOptions.defaults()))) {
      try {
        start.call();
        emit("started");
      } catch (Exception | Error e) {
        emit("threw " + e.getMessage() + " port-free=" + (free(port) == 1) + " " + (StopFromCodeMain.sdkHandlesTerm() ? "held" : "not held"));
      }
    }
  }

  /** From now on a thread that this one makes, and that takes its values, does {@code first} as it is made. */
  private static void eachThread(Runnable first) {
    InheritableThreadLocal<String> value = new InheritableThreadLocal<>() {
      @Override
      protected String childValue(String parents) {
        first.run();
        return parents;
      }
    };
    value.set("the application's");
  }

  private static void lastThread(String port, String how) throws Exception {
    Runnable none = () -> {
      throw new IllegalStateException("no thread can be made");
    };
    if (how.equals("drain")) {
      runtime(ChildServer.serving("serve:", Integer.parseInt(port))).run(context -> null, RunOptions.defaults().withBeforeReady(server -> {
        eachThread(none);
        server.drain();
      }));
    }
    role(port).run(context -> {
      context.onStop(() -> emit("callback"));
      eachThread(none);
      if (how.equals("throw")) {
        throw new IllegalStateException("main failed");
      }
      return null;
    });
  }

  private static void daemon(String port) {
    CompletableFuture<ServingHandle> bound = new CompletableFuture<>();
    Thread application = new Thread(() -> {
      try {
        role(port).run(context -> {
          context.onStop(() -> emit("callback"));
          bound.get().close();
          bound.get().closed().join();
          eachThread(() -> {
            try {
              Thread.sleep(400);
            } catch (InterruptedException e) {
              throw new AssertionError(e);
            }
          });
          throw new IllegalStateException("main failed");
        }, RunOptions.defaults().withBeforeReady(bound::complete));
      } catch (Exception e) {
        emit("run threw " + e);
      }
    });
    application.setDaemon(true);
    application.start();
    bound.join();
  }

  public static void main(String[] argv) throws Exception {
    LifecycleMain.readControls();
    switch (argv[0]) {
      case "again":
        again(argv[1], argv[2]);
        return;
      case "two-runs":
        twoRuns(argv[1], argv[2]);
        return;
      case "stopping":
        stopping(argv[1], argv[2], Integer.parseInt(argv[3]));
        return;
      case "rebind":
        rebind(argv[1], Integer.parseInt(argv[2]));
        return;
      case "cycle":
        inCode(argv[1]);
        echo(argv[1], "cycle");
        echo(argv[1], "plain");
        return;
      case "stuck":
        stuck(List.of(argv).subList(1, argv.length));
        return;
      case "stuck-log":
        logged(argv[1], StopStateMain::never);
        return;
      case "throwing-log":
        logged(argv[1], () -> {
          throw new IllegalStateException("the log is closed");
        });
        return;
      case "closed-report":
        closedReport(argv[1], argv[2]);
        return;
      case "speechless":
        role(argv[1]).run(context -> {
          throw new Speechless(argv[2]);
        });
        return;
      case "waiter":
        waiter(argv[1]);
        return;
      case "cleaning":
        cleaning(argv[1]);
        return;
      case "last-thread":
        lastThread(argv[1], argv[2]);
        return;
      case "daemon":
        daemon(argv[1]);
        return;
      case "no-thread":
        noThread(argv[1]);
        return;
      default:
        throw new IllegalArgumentException(argv[0]);
    }
  }
}
