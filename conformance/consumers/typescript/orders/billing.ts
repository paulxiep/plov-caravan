// The Billing service: the same code whether its callers are in this process or
// in another one.

import { currentTraceContext } from "caravan-rpc";
import { type BillingProvider, CardDeclined, NotFound } from "./billing.caravan.js";

const LIMIT_CENTS = 10_000;
const receipts = new Set<string>();
let issued = 0;

export const billing: BillingProvider = {
  charge({ customerId, amountCents, currency, signature }) {
    log("charge");
    if (amountCents > LIMIT_CENTS) {
      throw new CardDeclined("the card was declined", { details: { reason: `${customerId} may spend ${LIMIT_CENTS} cents` } });
    }
    issued += 1;
    const id = `${currency}-${issued}`;
    receipts.add(id);
    // A signed charge gives a document to keep: here, the signature itself.
    return signature.length === 0 ? { id, amountCents } : { id, amountCents, document: signature };
  },
  refund({ receiptId }) {
    log("refund");
    if (!receipts.delete(receiptId)) throw new NotFound("no such receipt");
  },
};

/** One line for each call, with the id of the trace it belongs to: the second part of a `traceparent`. */
function log(method: string): void {
  console.log(`billing: ${method} trace=${currentTraceContext().traceparent.split("-")[1] ?? ""}`);
}
