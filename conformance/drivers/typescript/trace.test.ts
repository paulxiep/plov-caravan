// echo_trace with forward over two hops, with no socket: the first dispatcher
// serves the provider of provider/, whose downstream is a real client of the
// SDK; the client's fetch is answered by a second dispatcher. The trace
// context bound for the first request must reach the second hop, and two
// concurrent calls with different contexts must not mix.
//
//     node --test trace.test.ts

import assert from "node:assert/strict";
import { createHash, timingSafeEqual } from "node:crypto";
import { after, test } from "node:test";
import { client, currentTraceContext, withTraceContext } from "caravan-rpc";
import { createDispatcher, fetchHandler } from "../../../rpc/typescript/dist/dispatch.js";
import { Conformance } from "./provider/conformance-1.2.0.caravan.ts";
import { conformanceProvider } from "./provider/provider.ts";

const TOKEN = "trace-token";
const DOWNSTREAM = "http://downstream.test";
const digest = (bytes: Uint8Array): Uint8Array => createHash("sha256").update(bytes).digest();

function handler(provider: ReturnType<typeof conformanceProvider>): (request: Request) => Promise<Response> {
  return fetchHandler(
    createDispatcher({
      interfaces: [{ wagon: Conformance }],
      auth: "bearer",
      sharedToken: TOKEN,
      maxBodyBytes: 65536,
      ready: () => true,
      provider: () => provider,
      equal: (a, b) => timingSafeEqual(digest(a), digest(b)),
      trace: { current: currentTraceContext, run: withTraceContext },
      report() {},
    }),
  ) as unknown as (request: Request) => Promise<Response>;
}

// The second hop answers what the client sends to DOWNSTREAM, after a delay that differs by request, so that two calls interleave.
const second = handler(conformanceProvider({ echoTrace: () => Promise.reject(new Error("the second hop forwards nothing")) }));
const received: { traceparent: string | null; text: string }[] = [];
const realFetch = globalThis.fetch;
globalThis.fetch = async (input: string | URL | Request, init?: RequestInit): Promise<Response> => {
  const request = new Request(input, init);
  assert.ok(request.url.startsWith(`${DOWNSTREAM}/_caravan/rpc/Conformance/echo_trace`), request.url);
  const body = (await request.clone().json()) as { args: { text: string } };
  received.push({ traceparent: request.headers.get("traceparent"), text: body.args.text });
  await new Promise((done) => setTimeout(done, body.args.text === "slow" ? 80 : 10));
  return second(request);
};
after(() => {
  globalThis.fetch = realFetch;
});

const downstream = client(Conformance, { url: DOWNSTREAM, token: TOKEN, timeoutMs: 5000 });
const first = handler(conformanceProvider(downstream));

async function echoTrace(context: { traceparent: string; tracestate: string }, text: string): Promise<unknown> {
  const response = await first(
    new Request("http://first.test/_caravan/rpc/Conformance/echo_trace", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Caravan-Rpc-Version": "2",
        "X-Caravan-Rpc-Interface": "Conformance@1.2.0",
        Authorization: `Bearer ${TOKEN}`,
        traceparent: context.traceparent,
        tracestate: context.tracestate,
      },
      body: JSON.stringify({ args: { forward: true, text } }),
    }),
  );
  assert.equal(response.status, 200);
  return response.json();
}

test("the trace context reaches the second hop, and two concurrent calls do not mix", async () => {
  const a = { traceparent: "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", tracestate: "congo=t61rcWkgMzE" };
  const b = { traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", tracestate: "rojo=00f067aa0ba902b7" };
  const [slow, fast] = await Promise.all([echoTrace(a, "slow"), echoTrace(b, "fast")]);
  assert.deepStrictEqual(slow, { ok: true, result: { ...a, forwarded: { ...a, text: "slow" } } });
  assert.deepStrictEqual(fast, { ok: true, result: { ...b, forwarded: { ...b, text: "fast" } } });
  assert.deepStrictEqual(
    received.sort((x, y) => x.text.localeCompare(y.text)),
    [
      { traceparent: b.traceparent, text: "fast" },
      { traceparent: a.traceparent, text: "slow" },
    ],
  );
  assert.deepStrictEqual(currentTraceContext(), { traceparent: "", tracestate: "" });
});
