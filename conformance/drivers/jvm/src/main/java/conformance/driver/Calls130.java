package conformance.driver;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.ClientOptions;
import conformance.generated.caller_1_3_0.Conformance;
import conformance.generated.caller_1_3_0.Conformance.BinaryRecord;
import conformance.generated.caller_1_3_0.Conformance.Mode;
import java.util.concurrent.CompletableFuture;

/** The calls of the caller generated from the description of Conformance 1.3.0. */
final class Calls130 implements Calls {
  private final Conformance client;

  Calls130(Caravan rpc, ClientOptions options) {
    this.client = rpc.client(Conformance.WAGON, options);
  }

  @Override
  public CompletableFuture<?> call(String method, Arguments a, CallContext ctx) {
    switch (method) {
      case "ping":
        return client.ping(ctx, Conformance.PingArgs.of());
      case "echo_scalars":
        return client.echoScalars(ctx, Conformance.EchoScalarsArgs.of(a.string("s"), a.integer("n"), a.number("f"), a.flag("flag"), a.nullableString("maybe")));
      case "echo_optional":
        {
          Conformance.EchoOptionalArgs args = Conformance.EchoOptionalArgs.of(a.string("req"));
          if (a.has("label")) {
            args = args.withLabel(a.string("label"));
          }
          if (a.has("tag")) {
            args = args.withTag(a.nullableString("tag"));
          }
          if (a.has("count")) {
            args = args.withCount(a.integer("count"));
          }
          return client.echoOptional(ctx, args);
        }
      case "echo_bytes":
        return client.echoBytes(ctx, Conformance.EchoBytesArgs.of(a.bytes("data")));
      case "echo_collections":
        {
          Arguments r = a.object("record");
          BinaryRecord record = new BinaryRecord(r.string("name"), r.has("note") ? r.nullableString("note") : null, r.bytes("payload"));
          Mode mode = Mode.fromWire(a.string("mode")).orElseThrow(() -> new IllegalArgumentException("not a mode: " + a.string("mode")));
          return client.echoCollections(ctx, Conformance.EchoCollectionsArgs.of(a.strings("items"), a.counts("counts"), mode, record));
        }
      case "fail_logical":
        {
          Conformance.FailLogicalArgs args = Conformance.FailLogicalArgs.of(a.string("code"), a.string("message"));
          if (a.has("with_details")) {
            args = args.withWithDetails(a.flag("with_details"));
          }
          return client.failLogical(ctx, args);
        }
      case "async_echo":
        {
          Conformance.AsyncEchoArgs args = Conformance.AsyncEchoArgs.of(a.string("text"));
          if (a.has("delay_ms")) {
            args = args.withDelayMs(a.integer("delay_ms"));
          }
          if (a.has("suffix")) {
            args = args.withSuffix(a.string("suffix"));
          }
          return client.asyncEcho(ctx, args);
        }
      case "echo_trace":
        {
          Conformance.EchoTraceArgs args = Conformance.EchoTraceArgs.of();
          if (a.has("forward")) {
            args = args.withForward(a.flag("forward"));
          }
          if (a.has("text")) {
            args = args.withText(a.string("text"));
          }
          return client.echoTrace(ctx, args);
        }
      default:
        throw new IllegalArgumentException("Conformance 1.3.0 has no method " + method);
    }
  }
}
