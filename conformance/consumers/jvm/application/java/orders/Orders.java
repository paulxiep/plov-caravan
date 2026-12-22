package orders;

import billing.Billing;
import caravan.rpc.CallContext;
import caravan.rpc.RpcTransportError;
import caravan.rpc.json.JsonValue;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import web.Answer;
import web.AnswerServer;
import web.Request;

/**
 * The Orders service. It calls the Billing it is given, wherever that runs, and compiles unchanged against a provider's
 * binding and a caller's.
 *
 * <pre>
 *   POST /charges?customer=c1&amp;amount=250&amp;currency=USD   the currency may be left out; the body is the signature, if any
 *   POST /refunds?receipt=USD-1
 * </pre>
 */
public final class Orders implements AnswerServer.Application {
  /** The largest integer every JSON reader keeps exactly. */
  private static final long MAX_CENTS = (1L << 53) - 1;

  private final BillingClients clients;

  public Orders(BillingClients clients) {
    this.clients = clients;
  }

  @Override
  public CompletionStage<Answer> answer(Request request) {
    return CompletableFuture.completedFuture(route(request));
  }

  private Answer route(Request request) {
    // What the request causes, in any process, is logged under its trace.
    CallContext context = CallContext.background().withTrace(request.traceparent(), request.tracestate());
    try {
      switch (request.method() + " " + request.path()) {
        case "POST /charges":
          return charge(context, request);
        case "POST /refunds":
          return refund(context, request);
        default:
          return Answer.error(404, "no such route");
      }
    } catch (Billing.CardDeclined declined) {
      return logical(402, declined.code(), declined.getMessage(), Map.of("details", new JsonValue.ObjectValue(Map.of("reason", new JsonValue.StringValue(declined.details().reason())))));
    } catch (Billing.NotFound missing) {
      return logical(404, missing.code(), missing.getMessage(), Map.of());
    } catch (RpcTransportError unavailable) {
      unavailable.printStackTrace();
      return Answer.error(502, "Billing is unavailable");
    }
  }

  private Answer charge(CallContext context, Request request) {
    Long amountCents = cents(request.query().get("amount"));
    if (amountCents == null) {
      return Answer.error(400, "amount is a number of cents");
    }
    // What the request does not give is left out of the call, so that Billing's own default applies.
    Billing.ChargeArgs args = Billing.ChargeArgs.of(request.query().getOrDefault("customer", ""), amountCents);
    if (request.body().length > 0) {
      args = args.withSignature(request.body());
    }
    String currency = request.query().get("currency");
    if (currency != null) {
      args = args.withCurrency(currency);
    }
    Billing.Receipt receipt = clients.forRequest(request.traceparent()).charge(context, args);
    Map<String, JsonValue> fields = new LinkedHashMap<>();
    fields.put("id", new JsonValue.StringValue(receipt.id()));
    fields.put("amountCents", JsonValue.NumberValue.of(receipt.amountCents()));
    if (receipt.document() != null) {
      fields.put("document", new JsonValue.StringValue(Base64.getEncoder().encodeToString(receipt.document())));
    }
    if (receipt.note() != null) {
      fields.put("note", new JsonValue.StringValue(receipt.note()));
    }
    return Answer.of(200, fields);
  }

  private Answer refund(CallContext context, Request request) {
    String receiptId = request.query().getOrDefault("receipt", "");
    clients.forRequest(request.traceparent()).refund(context, Billing.RefundArgs.of(receiptId));
    return Answer.of(200, Map.of("refunded", new JsonValue.StringValue(receiptId)));
  }

  private static Long cents(String text) {
    try {
      long cents = Long.parseLong(text); // a null text is a NumberFormatException too
      return -MAX_CENTS <= cents && cents <= MAX_CENTS ? cents : null;
    } catch (NumberFormatException notANumber) {
      return null;
    }
  }

  private static Answer logical(int status, String code, String message, Map<String, JsonValue> rest) {
    Map<String, JsonValue> fields = new LinkedHashMap<>();
    fields.put("error", new JsonValue.StringValue(code));
    fields.put("message", new JsonValue.StringValue(message));
    fields.putAll(rest);
    return Answer.of(status, fields);
  }
}
