package caravan.rpc;

import caravan.rpc.generated.Invoker;
import caravan.rpc.generated.LocalCall;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;

/**
 * A runtime: the providers registered in this process, and the clients that call them.
 *
 * <pre>{@code
 * Caravan rpc = Caravan.inProcess();
 * rpc.provide(Billing.WAGON, new LedgerBilling());
 * Billing billing = rpc.client(Billing.WAGON);
 * Receipt receipt = billing.charge(CallContext.background(), Billing.ChargeArgs.of("c1", 250)).join();
 * }</pre>
 *
 * <p><b>This version calls in process only.</b> It reads no settings, and it has no client for a
 * remote peer: asking for one ({@link ClientOptions#withUrl}, or a handle of a caller binding)
 * fails at once with {@link UnsupportedOperationException}. A call whose interface has no provider
 * here fails with {@link RpcContractError} {@code no-provider}. Where a call goes is decided at
 * each call, so a provider registered after a client was made is the one that call reaches.
 */
public final class Caravan {
  private final Map<Wagon<?, ?, ?>, Object> providers = new ConcurrentHashMap<>();

  private Caravan() {}

  /** A runtime whose clients call providers in this process. */
  public static Caravan inProcess() {
    return new Caravan();
  }

  /**
   * Registers {@code provider} for {@code wagon}, replacing any earlier one; calls made from now on
   * reach it. Only a provider binding's handle takes a provider: the handle of a caller binding is
   * a {@link Caller}, which this method does not accept.
   *
   * @throws IllegalArgumentException when {@code provider} does not implement the generated provider interface
   */
  public <C, P, B> void provide(Wagon<C, P, B> wagon, P provider) {
    Objects.requireNonNull(wagon, "wagon");
    Objects.requireNonNull(provider, "provider");
    if (!wagon.providerType().isInstance(provider)) {
      throw new IllegalArgumentException(
          "caravan-rpc: the provider of " + wagon.name() + " is a " + provider.getClass().getName() + ", which does not implement "
              + wagon.providerType().getName());
    }
    providers.put(wagon, provider);
  }

  /** The generated caller view of {@code wagon}, calling it where this runtime says. */
  public <C, B> C client(Caller<C, B> wagon) {
    return client(wagon, ClientOptions.defaults());
  }

  /**
   * The generated caller view of {@code wagon}, with arguments in code.
   *
   * @throws UnsupportedOperationException when the options or the handle ask for a client for a
   *     remote peer, which this version does not build
   */
  public <C, B> C client(Caller<C, B> wagon, ClientOptions options) {
    Objects.requireNonNull(wagon, "wagon");
    Objects.requireNonNull(options, "options");
    if (options.url().isPresent()) {
      throw new UnsupportedOperationException(
          "caravan-rpc: " + wagon.name() + ": a client for a remote peer (" + options.url().get()
              + ") is not built in this version of the SDK; only calls to a provider in this process are");
    }
    if (!(wagon instanceof Wagon)) {
      throw new UnsupportedOperationException(
          "caravan-rpc: " + wagon.name() + " comes from a caller binding (generated with --caller), which calls a remote peer;"
              + " a client for a remote peer is not built in this version of the SDK");
    }
    Wagon<?, ?, ?> provided = (Wagon<?, ?, ?>) wagon;
    return Objects.requireNonNull(wagon.callerView.apply(new InProcess(provided)), "caller view");
  }

  /** The generated blocking view of {@code wagon}: each method waits for the call and throws its error. */
  public <C, B> B blocking(Caller<C, B> wagon) {
    return blocking(wagon, ClientOptions.defaults());
  }

  /** The generated blocking view of {@code wagon}, with arguments in code; see {@link #client(Caller, ClientOptions)}. */
  public <C, B> B blocking(Caller<C, B> wagon, ClientOptions options) {
    return Objects.requireNonNull(wagon.blockingView.apply(client(wagon, options)), "blocking view");
  }

  /** The calls of one client: each goes to the provider registered for its handle when it is made. */
  private final class InProcess implements Invoker {
    private final Wagon<?, ?, ?> wagon;

    InProcess(Wagon<?, ?, ?> wagon) {
      this.wagon = wagon;
    }

    @Override
    public <P, A, R> CompletableFuture<R> call(String method, CallContext ctx, A args, LocalCall<P, A, R> local) {
      String what = wagon.name() + "." + method;
      if (ctx == null) {
        return CompletableFuture.failedFuture(new RpcContractError(0, "bad-argument", what + ": the call context is null; pass CallContext.background()"));
      }
      if (args == null) {
        return CompletableFuture.failedFuture(new RpcContractError(0, "bad-argument", what + ": the arguments are null"));
      }
      Object provider = providers.get(wagon);
      if (provider == null) {
        return CompletableFuture.failedFuture(new RpcContractError(
            0,
            "no-provider",
            what + ": " + wagon.name() + " has no provider in this process; provide one with provide(" + wagon.name()
                + ".WAGON, …). A client for a remote peer is not built in this version of the SDK"));
      }
      if (local == null) {
        throw new IllegalStateException("caravan-rpc: " + what + ": a provider binding's caller view gave no local call; generate the file again");
      }
      // The provider was checked against the handle's provider interface when it was registered.
      @SuppressWarnings("unchecked")
      P typed = (P) provider;
      return LocalCalls.invoke(what, typed, ctx, args, local);
    }
  }
}
