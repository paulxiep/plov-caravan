package orders;

import caravan.rpc.Caravan;
import caravan.rpc.StartupRefusal;
import com.sun.net.httpserver.HttpServer;
import java.util.concurrent.CountDownLatch;
import web.AnswerServer;

/** The Orders service as a program's main work, under whatever role the settings give the process. */
public final class OrdersProgram {
  private OrdersProgram() {}

  /** Runs until the process is stopped. */
  public static void run(Caravan rpc, BillingClients clients) throws Exception {
    try {
      rpc.run(context -> {
        // The process ends only after main has, so that the requests in progress are answered.
        context.waitForMain();
        // Settings the SDK refuses stop the program here, not at the first request.
        clients.forRequest("");
        HttpServer server = AnswerServer.start(new Orders(clients));
        try {
          new CountDownLatch(1).await();
        } catch (InterruptedException stopping) {
          // A stop signal under main+serve: interrupts this thread.
        } finally {
          server.stop(1); // at most a second for the requests in progress
        }
        return null;
      });
    } catch (StartupRefusal refusal) {
      // A process that serves is refused by the SDK itself, in this same form.
      System.err.println(refusal.line());
      System.exit(2);
    }
  }
}
