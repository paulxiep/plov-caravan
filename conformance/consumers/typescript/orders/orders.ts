// The Orders service: an HTTP server on PORT. It calls the Billing it is given,
// wherever that runs.
//
//   POST /charges?customer=c1&amount=250&currency=USD   the currency may be left out; the body is the signature, if any
//   POST /refunds?receipt=USD-1

import { createServer, type IncomingMessage } from "node:http";
import { buffer } from "node:stream/consumers";
import { RpcTransportError, withTraceContext } from "caravan-rpc";
import { type Billing, CardDeclined, NotFound } from "./billing.caravan.js";

interface Answer {
  readonly status: number;
  readonly body: unknown;
}

/** Serves until the server closes; fails when the port cannot be opened. */
export function startOrders(billing: Billing): Promise<void> {
  const server = createServer(async (request, response) => {
    // What the request causes, in any process, is logged under its trace.
    const trace = { traceparent: header(request, "traceparent"), tracestate: header(request, "tracestate") };
    const { status, body } = await withTraceContext(trace, () => answer(request, billing)).catch(failure);
    response.writeHead(status, { "Content-Type": "application/json" });
    response.end(JSON.stringify(body));
  });
  return new Promise((resolve, reject) => {
    server.on("close", resolve).on("error", reject).listen(Number(process.env.PORT ?? 8080));
  });
}

async function answer(request: IncomingMessage, billing: Billing): Promise<Answer> {
  const { pathname, searchParams } = new URL(request.url ?? "/", "http://orders");
  if (request.method === "POST" && pathname === "/charges") {
    const amountCents = Number(searchParams.get("amount") ?? NaN);
    if (!Number.isSafeInteger(amountCents)) return { status: 400, body: { error: "amount is a number of cents" } };
    const receipt = await billing.charge({
      customerId: searchParams.get("customer") ?? "",
      amountCents,
      currency: searchParams.get("currency") ?? undefined,
      signature: await buffer(request),
    });
    // The receipt as Billing gave it, but for its bytes, which JSON does not have,
    // and omittable null fields from Wire 2.
    const { document, note, ...rest } = receipt;
    return {
      status: 200,
      body: { ...rest, ...(document != null ? { document: document.toBase64() } : {}), ...(note != null ? { note } : {}) },
    };
  }
  if (request.method === "POST" && pathname === "/refunds") {
    const receiptId = searchParams.get("receipt") ?? "";
    await billing.refund({ receiptId });
    return { status: 200, body: { refunded: receiptId } };
  }
  return { status: 404, body: { error: "no such route" } };
}

function failure(error: unknown): Answer {
  if (error instanceof CardDeclined || error instanceof NotFound) {
    const { code, message, details } = error;
    return { status: error instanceof CardDeclined ? 402 : 404, body: { error: code, message, details } };
  }
  console.error(error);
  if (error instanceof RpcTransportError) return { status: 502, body: { error: "Billing is unavailable" } };
  return { status: 500, body: { error: "internal error" } };
}

function header(request: IncomingMessage, name: string): string {
  const value = request.headers[name];
  return typeof value === "string" ? value : "";
}
