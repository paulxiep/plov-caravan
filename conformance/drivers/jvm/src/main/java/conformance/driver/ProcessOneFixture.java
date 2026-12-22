package conformance.driver;

import caravan.rpc.Caravan;
import caravan.rpc.MainContext;
import caravan.rpc.RunOptions;
import caravan.rpc.ServeOptions;
import conformance.generated.provider_1_2_0.Conformance;
import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/**
 * What {@code conformance/jvm-process-one.sh} starts as process 1 of a container, to see each way {@code main} and a
 * stop can end the process. Its role and where it listens are the start-up contract's settings; the first argument is
 * the mode:
 *
 * <pre>
 * return         run(main): main enters, waits for the control {@code main-return}, and returns
 * interrupt      run(main), waited for: main enters and waits; a stop interrupts it, it says so, goes on for a second,
 *                which is longer than an idle server takes to drain, and says that it ends
 * closes         run(main), waited for: the before-ready hook closes the role's server and waits until it is closed;
 *                main, which is entered meanwhile, then goes on and waits; a stop interrupts it and it says so
 * cleanup-fails  run(main), waited for: main enters and waits inside a try-with-resources whose clean-up fails; a
 *                stop interrupts it, so the failure of the clean-up is suppressed on the interruption
 * shutdown       serve(Conformance), and an application shutdown hook that begins, says so, and waits up to
 *                twenty seconds
 * </pre>
 *
 * <p>Events go to standard output as JSON lines, like the other fixtures'. Controls arrive on standard input as
 * lines and are echoed as {@code {"event":"control","name":...}} once they are taken. The fixture adds no route and
 * no setting.
 */
public final class ProcessOneFixture {
  private static final CountDownLatch MAIN_RETURN = new CountDownLatch(1);
  private static final CountDownLatch HOOK_DONE = new CountDownLatch(1);
  /** Never released: what a main waits on until the stop interrupts it. */
  private static final CountDownLatch FOREVER = new CountDownLatch(1);

  private ProcessOneFixture() {}

  private static void event(String name, String more) {
    Events.emit("{\"event\":\"" + name + "\"" + more + "}");
  }

  private static void readControls() {
    Thread reader = new Thread(() -> {
      try (BufferedReader in = new BufferedReader(new InputStreamReader(System.in, StandardCharsets.UTF_8))) {
        for (String line = in.readLine(); line != null; line = in.readLine()) {
          String name = line.trim();
          if (name.isEmpty()) {
            continue;
          }
          if (name.equals("main-return")) {
            MAIN_RETURN.countDown();
          }
          event("control", ",\"name\":\"" + name + "\"");
        }
      } catch (java.io.IOException e) {
        // Standard input closes when the case ends.
      }
    }, "controls");
    reader.setDaemon(true);
    reader.start();
  }

  /** What main says when the stop interrupts it, which is only after every server refuses new calls. */
  private static void interrupted(MainContext context) {
    event("main-interrupted", ",\"stopping\":" + context.stopping());
  }

  /** What a main holds while it waits, and whose clean-up fails. */
  private static final class Cleanup implements AutoCloseable {
    void hold() throws InterruptedException {
      event("main-entered", "");
      FOREVER.await();
    }

    @Override
    public void close() {
      event("cleanup-ran", "");
      throw new IllegalStateException("clean-up failed after the stop");
    }
  }

  public static void main(String[] argv) {
    if (argv.length != 1) {
      System.err.println("usage: ProcessOneFixture return|interrupt|closes|cleanup-fails|shutdown");
      System.exit(64);
    }
    readControls();
    try {
      Caravan rpc = Caravan.create();
      rpc.provide(Conformance.WAGON, new Reference(() -> null));
      switch (argv[0]) {
        case "return":
          rpc.run(context -> {
            event("main-entered", "");
            MAIN_RETURN.await();
            event("main-returned", "");
            return null;
          });
          break;
        case "interrupt":
          rpc.run(context -> {
            context.waitForMain();
            event("main-entered", "");
            try {
              FOREVER.await();
            } catch (InterruptedException e) {
              interrupted(context);
              Thread.sleep(1000);
              event("main-ended", "");
            }
            return null;
          });
          break;
        case "closes":
          rpc.run(context -> {
            context.waitForMain();
            event("main-entered", "");
            try {
              HOOK_DONE.await();
              event("main-continues", "");
              FOREVER.await();
            } catch (InterruptedException e) {
              interrupted(context);
            }
            return null;
          }, RunOptions.defaults().withBeforeReady(handle -> {
            handle.close();
            handle.closed().get(10, TimeUnit.SECONDS);
            event("hook-closed", ",\"ready\":" + handle.ready());
            HOOK_DONE.countDown();
          }));
          break;
        case "cleanup-fails":
          rpc.run(context -> {
            context.waitForMain();
            try (Cleanup cleanup = new Cleanup()) {
              cleanup.hold();
            }
            return null;
          });
          break;
        case "shutdown":
          Runtime.getRuntime().addShutdownHook(new Thread(() -> {
            event("hook-begun", "");
            try {
              if (!new CountDownLatch(1).await(20, TimeUnit.SECONDS)) {
                event("hook-ended", "");
              }
            } catch (InterruptedException e) {
              Thread.currentThread().interrupt();
            }
          }, "application-shutdown"));
          rpc.serve(ServeOptions.defaults().withWagons(Conformance.WAGON));
          break;
        default:
          System.err.println("usage: ProcessOneFixture return|interrupt|closes|cleanup-fails|shutdown");
          System.exit(64);
      }
    } catch (Exception | Error e) {
      e.printStackTrace();
      System.exit(1);
    }
  }
}
