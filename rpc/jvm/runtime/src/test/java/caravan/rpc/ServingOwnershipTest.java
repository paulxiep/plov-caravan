package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import fixtures.conformance.Conformance;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.TimeUnit;
import java.util.function.Consumer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

/**
 * Where a client's calls go around the start and the end of a server ({@code wire/startup-v2.md} §8):
 * this process has a provider of the interface its role serves, and a live peer has another. What the
 * role says is local until serving has begun, which a start that fails never does; from then on what
 * is served decides, and the last close sends the calls to the peer.
 */
class ServingOwnershipTest {
  /** Each provider that was called, by its name. */
  private final List<String> called = new CopyOnWriteArrayList<>();
  private ServingHandle peer;
  private ServerSocket occupied;
  private Caravan rpc;
  /** A client from before any start. */
  private Conformance saved;

  private final class Named extends ConformanceProvider {
    private final String name;

    Named(String name) {
      super(null);
      this.name = name;
    }

    @Override
    public CompletionStage<Void> ping(CallContext ctx, Conformance.PingInput args) {
      called.add(name);
      return CompletableFuture.completedFuture(null);
    }
  }

  @BeforeEach
  void aPeerAndAnAddressThatIsTaken() throws IOException {
    Caravan other = Caravan.create(Map.of("CARAVAN_RPC_TOKEN_CONFORMANCE", ChildServer.TOKEN));
    other.provide(Conformance.WAGON, new Named("peer"));
    peer = other.serve(anywhere().withHostManagedSignals());
    occupied = new ServerSocket();
    occupied.bind(new InetSocketAddress(InetAddress.getByName("127.0.0.1"), 0));
    Map<String, String> settings = ChildServer.serving("main+serve:", occupied.getLocalPort());
    settings.put("CARAVAN_RPC_PEER_CONFORMANCE", "http://127.0.0.1:" + peer.port());
    rpc = Caravan.create(settings);
    rpc.provide(Conformance.WAGON, new Named("local"));
    saved = rpc.client(Conformance.WAGON);
    assertEquals("local local", calls());
  }

  @AfterEach
  void close() throws IOException {
    occupied.close();
    peer.close();
    peer.closed().join();
  }

  private static ServeOptions anywhere() {
    return ServeOptions.defaults().withWagons(Conformance.WAGON).withHost("127.0.0.1").withPort(0);
  }

  /** Who answers the saved client and a fresh one. */
  private String calls() {
    called.clear();
    for (Conformance client : List.of(saved, rpc.client(Conformance.WAGON))) {
      client.ping(CallContext.background(), Conformance.PingArgs.of()).orTimeout(10, TimeUnit.SECONDS).join();
    }
    return String.join(" ", called);
  }

  private void end(ServingHandle server) throws Exception {
    server.close();
    server.closed().get(10, TimeUnit.SECONDS);
  }

  @Test
  void aBindThatFailsLeavesTheCallsWhereTheyWere() throws Exception {
    assertThrows(UncheckedIOException.class, () -> rpc.run(context -> null));
    assertEquals("local local", calls(), "after a failed bind, through run");
    assertThrows(UncheckedIOException.class, () -> rpc.serve());
    assertEquals("local local", calls(), "after a failed bind, through serve");
    occupied.close();
    ServingHandle retry = rpc.serve();
    assertEquals("local local", calls(), "while serving");
    end(retry);
    assertEquals("peer peer", calls(), "after the last close");
  }

  @Test
  void aStartWithoutItsThreadsLeavesTheCallsWhereTheyWere() throws Exception {
    occupied.close();
    for (String missing : List.of("caravan-rpc-serving", "caravan-rpc-before-ready")) {
      Consumer<Thread> starter = thread -> {
        if (thread.getName().startsWith(missing)) {
          throw new OutOfMemoryError("unable to create native thread");
        }
        thread.start();
      };
      assertThrows(OutOfMemoryError.class, () -> new Lifecycle(rpc, starter).run(context -> null, RunOptions.defaults()));
      assertEquals("local local", calls(), "after a run without the thread " + missing);
    }
    assertThrows(OutOfMemoryError.class, () -> new Lifecycle(rpc, thread -> {
      throw new OutOfMemoryError("unable to create native thread");
    }).serve(ServeOptions.defaults()));
    assertEquals("local local", calls(), "after a serve without its thread");
  }

  /** An exception the compiler knows nothing of, as code in Kotlin or Scala can throw it: a thread class's or a class loader's. */
  @Test
  void aStartThatFailsWithAnUndeclaredExceptionGivesTheSignalsBack() throws Exception {
    occupied.close();
    IOException undeclared = new IOException("undeclared");
    for (String missing : List.of("caravan-rpc-serving", "caravan-rpc-before-ready")) {
      Consumer<Thread> starter = thread -> {
        if (thread.getName().startsWith(missing)) {
          throw ServingOwnershipTest.<RuntimeException>unchecked(undeclared);
        }
        thread.start();
      };
      assertSame(undeclared, assertThrows(IOException.class, () -> new Lifecycle(rpc, starter).run(context -> null, RunOptions.defaults())), missing);
      nothingHoldsTheSignals("a run beside main without the thread " + missing);
    }
    Consumer<Thread> none = thread -> {
      throw ServingOwnershipTest.<RuntimeException>unchecked(undeclared);
    };
    assertSame(undeclared, assertThrows(IOException.class, () -> new Lifecycle(rpc, none).serve(ServeOptions.defaults())));
    nothingHoldsTheSignals("a serve without its thread");
    Caravan alone = Caravan.create(ChildServer.serving("serve:", ChildServer.freePort()));
    alone.provide(Conformance.WAGON, new Named("alone"));
    assertSame(undeclared, assertThrows(IOException.class, () -> new Lifecycle(alone, none).run(context -> null, RunOptions.defaults())));
    nothingHoldsTheSignals("a run that only serves without its thread");
  }

  @SuppressWarnings("unchecked")
  private static <E extends Throwable> E unchecked(Throwable thrown) throws E {
    throw (E) thrown;
  }

  /** The stop's thread, no daemon, is there for as long as anything holds the signals. */
  private static void nothingHoldsTheSignals(String after) throws Exception {
    assertEquals(0, ChildServer.poll(() -> (int) Thread.getAllStackTraces().keySet().stream()
        .filter(thread -> thread.getName().equals("caravan-rpc-stop") && !thread.isDaemon()).count(), 0), after);
  }

  @Test
  void aStartThatFailsBesideAServerChangesNothingUntilThatOneCloses() throws Exception {
    ServingHandle active = rpc.serve(anywhere());
    assertThrows(UncheckedIOException.class, () -> rpc.serve());
    assertThrows(UncheckedIOException.class, () -> rpc.run(context -> null));
    assertEquals("local local", calls(), "the other server still serves it");
    end(active);
    assertEquals("peer peer", calls(), "after the last close");
  }

  @Test
  void aHookThatFailsClosesAServerThatHadBegunToServe() throws Exception {
    occupied.close();
    IllegalStateException failed = assertThrows(IllegalStateException.class, () -> rpc.serve(ServeOptions.defaults().withBeforeReady(server -> {
      assertEquals("local local", calls());
      throw new IOException("the application's start-up failed");
    })));
    assertEquals("caravan-rpc: the before-ready hook failed", failed.getMessage());
    assertEquals("the application's start-up failed", failed.getCause().getMessage());
    assertEquals("peer peer", calls(), "it was bound and owned its interfaces: its close is a last close");
  }

  @Test
  void theThreadThatKeepsTheJvmIsNamedAfterThePort() throws Exception {
    ServingHandle server = rpc.serve(anywhere());
    String name = "caravan-rpc-serving-" + server.port();
    assertTrue(Thread.getAllStackTraces().keySet().stream().anyMatch(thread -> thread.getName().equals(name) && !thread.isDaemon()), name);
    end(server);
  }
}
