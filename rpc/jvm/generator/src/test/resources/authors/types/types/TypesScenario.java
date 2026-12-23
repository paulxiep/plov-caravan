package types;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;

/** Every default of the Types description, as a provider receives it when the caller leaves it out, and given values. */
public final class TypesScenario implements Types.Provider {
  private volatile Types.AllInput seen;

  @Override
  public CompletionStage<List<Map<String, Double>>> all(CallContext ctx, Types.AllInput args) {
    seen = args;
    return CompletableFuture.completedFuture(null);
  }

  public static List<String> run() {
    List<String> log = new ArrayList<>();
    Caravan rpc = Caravan.inProcess();
    TypesScenario provider = new TypesScenario();
    rpc.provide(Types.WAGON, provider);
    Types.Blocking blocking = rpc.blocking(Types.WAGON);
    Types.AllArgs args = Types.AllArgs.of(true, 1L, 0.5, "t", new byte[] {1}, null, null, null, null, null, List.of(), null, null);
    log.add("result: " + blocking.all(CallContext.background(), args));
    Types.AllInput in = provider.seen;
    log.add("flag " + in.dFlag() + " count " + in.dCount() + " ratio " + in.dRatio() + " small " + in.dSmall());
    log.add("text exact " + in.dText().equals("a\"b\\c\n\u00e9\ud83d\ude00\u0001*/") + " blob " + Arrays.toString(in.dBlob()));
    log.add("maybe " + in.dMaybe() + " maybe set " + in.dMaybeSet() + " list " + in.dList() + " empty " + in.dEmpty() + " map " + in.dMap());
    log.add("node " + in.dNode() + " kind " + in.dKind() + " wire " + in.dKind().wire() + " from wire " + Types.Kind.fromWire("leaf").orElseThrow());
    blocking.all(CallContext.background(), args.withDMaybeSet(null).withDFlag(false).withDKind(Types.Kind.LEAF).withDList(Arrays.asList(null, 4L)));
    in = provider.seen;
    log.add("given: maybe set " + in.dMaybeSet() + " flag " + in.dFlag() + " kind " + in.dKind() + " list " + in.dList());
    try {
      args.withDText(null);
      log.add("null for a parameter that is not nullable: accepted");
    } catch (NullPointerException e) {
      log.add("null for a parameter that is not nullable: " + e.getMessage());
    }
    try {
      Types.AllArgs.of(true, 1L, 0.5, null, new byte[0], null, null, null, null, null, List.of(), null, null);
      log.add("null required: accepted");
    } catch (NullPointerException e) {
      log.add("null required: " + e.getMessage());
    }
    return log;
  }
}
