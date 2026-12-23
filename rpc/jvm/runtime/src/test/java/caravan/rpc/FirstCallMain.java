package caravan.rpc;

import fixtures.conformance.Conformance;
import java.time.Duration;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;

/**
 * The first remote call in a fresh JVM, to a peer that never answers, under a context deadline of
 * {@code args[0]} milliseconds (300 unless given): {@code FIRST-CALL … PASS} when the call ends no
 * earlier than its deadline and at most 200 ms after it. The client is built first, as an
 * application builds it; the time is taken from just before the context is made. {@link
 * DeadlinesTest} runs it with {@link SlowClassPath} as the system class loader.
 */
final class FirstCallMain {
  private FirstCallMain() {}

  public static void main(String[] args) throws Exception {
    long deadlineMs = args.length > 0 ? Long.parseLong(args[0]) : 300;
    boolean pass;
    try (RawPeer peer = new RawPeer(RawPeer.stall())) {
      Conformance client = Caravan.inProcess().client(Conformance.WAGON,
          ClientOptions.defaults().withUrl(peer.url()).withToken("chk-token").withTimeout(Duration.ofMillis(5000)));
      long t0 = System.nanoTime();
      CompletableFuture<Void> call = client.ping(CallContext.background().withTimeout(Duration.ofMillis(deadlineMs)), Conformance.PingArgs.of());
      long returned = System.nanoTime();
      String outcome;
      try {
        call.get(10, TimeUnit.SECONDS);
        outcome = "ok";
      } catch (java.util.concurrent.ExecutionException e) {
        Throwable failure = RpcError.unwrap(e);
        outcome = failure instanceof RpcTransportError
            ? "RpcTransportError timedOut=" + ((RpcTransportError) failure).timedOut() + " written=" + ((RpcTransportError) failure).requestWritten() + " "
                + failure.getMessage()
            : failure.toString();
      }
      long endedMs = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - t0);
      pass = endedMs >= deadlineMs && endedMs <= deadlineMs + 200 && outcome.startsWith("RpcTransportError timedOut=true");
      ClassLoader loader = ClassLoader.getSystemClassLoader();
      String classPath = loader.getClass().getSimpleName();
      if (classPath.equals("SlowClassPath")) {
        classPath += " delay=" + loader.getClass().getField("DELAY_MS").getLong(null) + "ms classes="
            + ((java.util.concurrent.atomic.AtomicInteger) loader.getClass().getField("DEFINED").get(null)).get();
      }
      System.out.println("FIRST-CALL jdk=" + System.getProperty("java.runtime.version") + " loader=" + classPath + " deadline=" + deadlineMs + "ms returnedAfterMs="
          + TimeUnit.NANOSECONDS.toMillis(returned - t0) + " endedMs=" + endedMs + " expected=[" + deadlineMs + "," + (deadlineMs + 200) + "] "
          + (pass ? "PASS" : "FAIL") + " outcome=" + outcome);
    }
    System.out.flush();
    System.exit(pass ? 0 : 1);
  }
}
