// The eight methods of the `Conformance` interface (wire/wire-v2.md section 6),
// written as an author writes a provider. A server provides this, and the
// dispatcher's tests call it.

import { currentTraceContext, RpcRemoteError } from "caravan-rpc";
import { setTimeout as sleep } from "node:timers/promises";
import { CardDeclined, type Conformance, type ConformanceProvider } from "./conformance-1.2.0.caravan.ts";

// What `fail_logical` answers when it is asked for details.
const DETAILS = { field: "amount", retryable: false } as const;

/**
 * The provider of `Conformance`. `echoTrace` with `forward` calls `downstream`,
 * the `Conformance` this one is configured to forward to.
 */
export function conformanceProvider(downstream: Pick<Conformance, "echoTrace">): ConformanceProvider {
  return {
    ping() {},

    echoScalars: ({ s, n, f, flag, maybe }) => ({ s, n, f, flag, maybe }),

    echoOptional: ({ req, label, tag, count }) => ({ req, label, tag, count }),

    echoBytes: ({ data }) => data,

    echoCollections: ({ items, counts, mode, record }) => ({ items, counts, mode, record }),

    failLogical({ code, message, withDetails }) {
      // A declared error carries its declared details; any other code answers as the remote error it is.
      if (withDetails && code === CardDeclined.code) throw new CardDeclined(message, { details: DETAILS });
      throw new RpcRemoteError(code, message, withDetails ? { details: DETAILS } : undefined);
    },

    async asyncEcho({ text, delayMs }) {
      await sleep(delayMs);
      return text;
    },

    async echoTrace({ forward, text }) {
      const { traceparent, tracestate } = currentTraceContext();
      if (!forward) return { traceparent, tracestate, forwarded: null };
      const onward = await downstream.echoTrace({ forward: false, text });
      return { traceparent, tracestate, forwarded: { traceparent: onward.traceparent, tracestate: onward.tracestate, text } };
    },
  };
}
