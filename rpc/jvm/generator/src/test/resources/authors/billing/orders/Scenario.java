package orders;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.ClientOptions;
import caravan.rpc.RpcContractError;
import caravan.rpc.RpcError;
import caravan.rpc.RpcRemoteError;
import caravan.rpc.RpcTransportError;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.function.BiFunction;

/** A Java caller of Billing in process, as an author writes it. Each line of the log is one observation. */
public final class Scenario {
  private Scenario() {}

  public static List<String> run() {
    List<String> log = new ArrayList<>();
    CallContext ctx = CallContext.background();
    Caravan rpc = Caravan.inProcess();
    Billing billing = rpc.client(Billing.WAGON);
    // A method saved before any provider: where it goes is decided at each call.
    BiFunction<CallContext, Billing.ChargeArgs, CompletableFuture<Billing.Receipt>> saved = billing::charge;
    try {
      saved.apply(ctx, Billing.ChargeArgs.of("c1", 250)).join();
      log.add("no provider: answered");
    } catch (CompletionException e) {
      RpcContractError refused = (RpcContractError) RpcError.unwrap(e);
      log.add("no provider: " + refused.code() + " status " + refused.status());
    }
    Ledger ledger = new Ledger();
    rpc.provide(Billing.WAGON, ledger);
    Billing.Receipt receipt = saved.apply(ctx, Billing.ChargeArgs.of("c1", 250)).join();
    log.add("defaults: " + receipt.id() + " " + receipt.amountCents() + " " + receipt.note() + " document " + receipt.document());
    Billing.Receipt given = billing.charge(ctx, Billing.ChargeArgs.of("c1", 300).withCurrency("USD").withSignature(new byte[] {1, 2, 3})).join();
    log.add("given: " + given.id() + " " + given.note() + " document " + Arrays.toString(given.document()));
    Billing.Blocking blocking = rpc.blocking(Billing.WAGON);
    try {
      blocking.charge(ctx, Billing.ChargeArgs.of("declined", 1));
      log.add("declined: answered");
    } catch (Billing.CardDeclined e) {
      log.add("declined: " + e.code() + " " + e.getMessage() + " " + e.details().reason());
    }
    try {
      billing.charge(ctx, Billing.ChargeArgs.of("declined", 1)).join();
    } catch (CompletionException e) {
      RpcRemoteError remote = (RpcRemoteError) RpcError.unwrap(e);
      log.add("declined async: " + remote.getClass().getSimpleName() + " " + remote.code() + " " + ((Billing.Decline) remote.details()).reason());
    }
    blocking.refund(ctx, Billing.RefundArgs.of(receipt.id()));
    log.add("refunded: " + receipt.id());
    try {
      blocking.refund(ctx, Billing.RefundArgs.of(receipt.id()));
      log.add("refund twice: answered");
    } catch (Billing.NotFound e) {
      log.add("refund twice: " + e.code() + " " + e.getMessage());
    }
    try {
      billing.charge(ctx, null).join();
    } catch (CompletionException e) {
      RpcContractError refused = (RpcContractError) RpcError.unwrap(e);
      log.add("null arguments: " + refused.code() + " status " + refused.status());
    }
    try {
      // An address in code calls over the wire; nothing listens on port 9, so the connection is refused.
      Billing remote = rpc.client(Billing.WAGON, ClientOptions.defaults().withUrl("http://127.0.0.1:9").withTimeout(Duration.ofSeconds(5)));
      remote.charge(ctx, Billing.ChargeArgs.of("c1", 250)).join();
      log.add("remote call: answered");
    } catch (CompletionException e) {
      RpcTransportError failed = (RpcTransportError) RpcError.unwrap(e);
      log.add("remote call: status " + failed.status() + ", request written " + failed.requestWritten());
    }
    log.add("executions: " + ledger.executions.get());
    log.add("handle: " + Billing.WAGON + " " + Billing.WAGON.descriptionPath() + " " + Billing.WAGON.digest().equals(Billing.WAGON.description().digest()));
    return log;
  }
}
