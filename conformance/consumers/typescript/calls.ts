// The smallest calls through the modules the installed package generated beside
// this file: in process, then over the wire against a node:http server of its
// own that checks the bytes of each request and answers fixed ones. scenario.sh
// runs it as compiled TypeScript and, with its types removed, as JavaScript.
//
// It imports the generated modules and caravan-rpc, never
// caravan-rpc/generated: a file that names that is taken for a damaged module
// by the wagon list.

import { createServer } from "node:http";
import { client, provide } from "caravan-rpc";
import { Audit } from "./audit.caravan.js";
import { Billing, type BillingProvider, CardDeclined, NotFound, type Receipt } from "./billing.caravan.js";

// A provider of Billing: its defaulted arguments arrive filled in.
const billing: BillingProvider = {
  charge({ customerId, amountCents, currency, signature }): Receipt {
    if (amountCents > 10_000) throw new CardDeclined("declined", { details: { reason: `limit for ${customerId}` } });
    return { amountCents, id: `${currency}-${signature.length}` };
  },
  async refund({ receiptId }) {
    if (receiptId === "") throw new NotFound("no such receipt");
  },
};

function check(condition: boolean, what: string): void {
  if (!condition) throw new Error(`calls: ${what}`);
}

check(Object.prototype.toString.call(Billing) === "[object Wagon]", "Billing is a provider's wagon");
check(Object.prototype.toString.call(Audit) === "[object Caller]", "Audit is a caller");
const declined = new CardDeclined("declined", { details: { reason: "limit" } });
check(declined instanceof Error && declined.code === "CardDeclined" && declined.name === "CardDeclined", "the error's code and name are its wire code");
check(declined.details.reason === "limit" && declined.message === "declined", "the error carries its details");

// In process: the defaults applied, the declared error caught by its class.
provide(Billing, billing);
const local = client(Billing);
check((await local.charge({ customerId: "c1", amountCents: 250 })).id === "EUR-0", "an in-process call applies the defaults");
try {
  await local.charge({ customerId: "c2", amountCents: 20_000 });
  check(false, "CardDeclined is thrown in process");
} catch (error) {
  if (!(error instanceof CardDeclined)) throw error;
  check(error.details.reason === "limit for c2", "the in-process error is the provider's");
}

// Over the wire: a defaulted argument left out is not sent, and bytes are base64 both ways.
const expected = [
  { body: '{"args":{"customer_id":"c1","amount_cents":250}}', answer: '{"ok":true,"result":{"amount_cents":250,"id":"EUR-9"}}' },
  { body: '{"args":{"customer_id":"c2","amount_cents":250,"signature":"AH//"}}', answer: '{"ok":true,"result":{"amount_cents":250,"document":"/wAB","id":"EUR-10"}}' },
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
    h["x-caravan-rpc-interface"] === "Billing@2.0.0" &&
    h["authorization"] === "Bearer consumer-token" &&
    body === want.body;
  response.writeHead(ok ? 200 : 500, { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2" });
  response.end(ok ? want.answer : JSON.stringify({ ok: false, error: { code: "unexpected", message: `${request.url} ${JSON.stringify(h)} ${body}` } }));
});
await new Promise<void>((done) => server.listen(0, "127.0.0.1", done));
const address = server.address();
const remote = client(Billing, { url: `http://127.0.0.1:${typeof address === "object" && address !== null ? address.port : 0}`, token: "consumer-token" });
const charged = await remote.charge({ customerId: "c1", amountCents: 250 });
check(charged.amountCents === 250 && charged.id === "EUR-9" && !("note" in charged) && !("document" in charged), "the remote receipt decodes");
const signed = await remote.charge({ customerId: "c2", amountCents: 250, signature: Uint8Array.of(0, 127, 255) });
check(signed.document instanceof Uint8Array && signed.document.join() === "255,0,1", "the remote receipt's bytes decode");
try {
  await remote.charge({ customerId: "c3", amountCents: 20_000, currency: "USD" });
  check(false, "CardDeclined is thrown over the wire");
} catch (error) {
  if (!(error instanceof CardDeclined)) throw error;
  check(error.details.reason === "remote limit" && error.message === "declined", "the remote error is the declared one");
}
server.close();
console.log("calls: ok");
