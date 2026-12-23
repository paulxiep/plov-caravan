package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.time.Duration;
import java.time.Instant;
import java.util.NoSuchElementException;
import java.util.concurrent.CompletionException;
import java.util.concurrent.ExecutionException;
import org.junit.jupiter.api.Test;

/** The parts of the runtime an author touches directly: optional arguments, the context, the errors. */
class RuntimeSurfaceTest {
  @Test
  void anOptionalArgumentKeepsLeftOutNullAndAValueApart() {
    Opt<String> absent = Opt.absent();
    Opt<String> nothing = Opt.of(null);
    Opt<String> value = Opt.of("EUR");
    assertFalse(absent.isPresent());
    assertTrue(nothing.isPresent());
    assertNull(nothing.get());
    assertEquals("EUR", value.get());
    assertThrows(NoSuchElementException.class, absent::get);
    assertEquals("default", absent.orDefault(() -> "default"));
    assertNull(nothing.orDefault(() -> "default"));
    assertNotEquals(absent, nothing);
    assertEquals(Opt.of(new byte[] {1, 2}), Opt.of(new byte[] {1, 2}));
    assertEquals(Opt.of(new byte[] {1, 2}).hashCode(), Opt.of(new byte[] {1, 2}).hashCode());
    assertEquals("Opt.absent", absent.toString());
    assertEquals("Opt[null]", nothing.toString());
  }

  @Test
  void aContextKeepsTheEarlierDeadline() {
    Instant soon = Instant.parse("2026-12-20T10:00:00Z");
    CallContext ctx = CallContext.background().withDeadline(soon);
    assertEquals(soon, ctx.deadline().orElseThrow());
    assertSame(ctx, ctx.withDeadline(soon.plusSeconds(5)));
    assertEquals(soon.minusSeconds(5), ctx.withDeadline(soon.minusSeconds(5)).deadline().orElseThrow());
    assertTrue(CallContext.background().deadline().isEmpty());
    assertTrue(CallContext.background().withTimeout(Duration.ofSeconds(1)).deadline().isPresent());
  }

  @Test
  void unwrapRemovesEveryLayerTheFuturesAdd() {
    RpcRemoteError error = new RpcRemoteError("Oops", "message", null);
    assertSame(error, RpcError.unwrap(new CompletionException(new ExecutionException(new CompletionException(error)))));
    CompletionException empty = new CompletionException("no cause", null);
    assertSame(empty, RpcError.unwrap(empty));
    assertEquals("message", error.getMessage());
    // A provider can throw an empty code, so that its caller is answered 500 internal (the shared
    // vector raw-empty-logical-code); a caller never receives one.
    assertEquals("", new RpcRemoteError("", "message", null).code());
    RpcContractError refused = new RpcContractError(0, "no-provider", "why");
    assertEquals(0, refused.status());
    assertEquals("no-provider", refused.code());
  }
}
