// A TypeScript application using the modules the installed package generated
// beside it, and the package itself. scenario.sh compiles it with the strict
// options of tsconfig.json and runs the emitted JavaScript. It imports the
// generated modules and caravan-rpc, never caravan-rpc/generated: a file that
// names that is taken for a damaged module by the wagon list.
//
// Billing is provided and called in process, then called over the wire
// against a node:http server of its own that checks the request it receives.

import { client, provide } from "caravan-rpc";
import { createServer } from "node:http";
import { Audit } from "./audit.caravan.js";
import { Billing, type BillingProvider, CardDeclined, NotFound, type Receipt } from "./billing.caravan.js";

// A provider of Billing: its defaulted argument arrives filled in.
export const billing: BillingProvider = {
  charge({ customerId, amountCents, currency }): Receipt {
    if (amountCents > 10_000) throw new CardDeclined("declined", { details: { reason: `limit for ${customerId}` } });
    return { amountCents, id: `${currency}-1` };
  },
  async refund({ receiptId }) {
    if (receiptId === "") throw new NotFound("no such receipt");
  },
};

function check(condition: boolean, what: string): void {
  if (!condition) throw new Error(`typescript consumer: ${what}`);
}

check(Object.prototype.toString.call(Billing) === "[object Wagon]", "Billing is a provider's wagon");
check(Object.prototype.toString.call(Audit) === "[object Caller]", "Audit is a caller");
const receipt = billing.charge({ customerId: "c1", amountCents: 250, currency: "EUR" });
check(!(receipt instanceof Promise) && receipt.id === "EUR-1", "the provider answers");
try {
  billing.charge({ customerId: "c1", amountCents: 20_000, currency: "EUR" });
  check(false, "CardDeclined is thrown");
} catch (error) {
  if (!(error instanceof CardDeclined)) throw error;
  check(error.code === "CardDeclined" && error.name === "CardDeclined", "the error's code and name are its wire code");
  check(error.details.reason === "limit for c1" && error.message === "declined", "the error carries its details");
}
await billing.refund({ receiptId: "EUR-1" });

// In process: the default applied, the declared error caught by its class.
provide(Billing, billing);
const local = client(Billing);
check((await local.charge({ customerId: "c1", amountCents: 250 })).id === "EUR-1", "an in-process call applies the default");
try {
  await local.charge({ customerId: "c2", amountCents: 20_000 });
  check(false, "CardDeclined is thrown in process");
} catch (error) {
  if (!(error instanceof CardDeclined)) throw error;
  check(error.details.reason === "limit for c2", "the in-process error is the provider's");
}

// Over the wire: the server checks each request and answers a receipt, then CardDeclined.
const expected = [
  { body: '{"args":{"customer_id":"c1","amount_cents":250}}', answer: '{"ok":true,"result":{"amount_cents":250,"id":"EUR-9"}}' },
  { body: '{"args":{"customer_id":"c3","amount_cents":20000,"currency":"USD"}}', answer: '{"ok":false,"error":{"code":"CardDeclined","message":"declined","details":{"reason":"remote limit"}}}' },
];
const server = createServer(async (request, response) => {
  let body = "";
  for await (const chunk of request) body += new TextDecoder().decode(chunk);
  const want = expected.shift();
  const h = request.headers;
  const ok =
    want !== undefined &&
    request.method === "POST" &&
    request.url === "/_caravan/rpc/Billing/charge" &&
    h["content-type"] === "application/json" &&
    h["x-caravan-rpc-version"] === "2" &&
    h["x-caravan-rpc-interface"] === "Billing@1.4.0" &&
    h["authorization"] === "Bearer consumer-token" &&
    body === want.body;
  response.writeHead(ok ? 200 : 500, { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2" });
  response.end(ok ? want.answer : JSON.stringify({ ok: false, error: { code: "unexpected", message: `${request.url} ${JSON.stringify(h)} ${body}` } }));
});
await new Promise<void>((done) => server.listen(0, "127.0.0.1", done));
const address = server.address();
const remote = client(Billing, { url: `http://127.0.0.1:${typeof address === "object" && address !== null ? address.port : 0}`, token: "consumer-token" });
const charged = await remote.charge({ customerId: "c1", amountCents: 250 });
check(charged.amountCents === 250 && charged.id === "EUR-9" && !("note" in charged), "the remote receipt decodes");
try {
  await remote.charge({ customerId: "c3", amountCents: 20_000, currency: "USD" });
  check(false, "CardDeclined is thrown over the wire");
} catch (error) {
  if (!(error instanceof CardDeclined)) throw error;
  check(error.details.reason === "remote limit" && error.message === "declined", "the remote error is the declared one");
}
server.close();
console.log("typescript consumer: ok");
