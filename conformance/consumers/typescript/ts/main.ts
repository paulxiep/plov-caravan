// A TypeScript application using the modules the installed package generated
// beside it. scenario.sh compiles it with the strict options of tsconfig.json
// and runs the emitted JavaScript. It imports only the generated modules: a
// file that names caravan-rpc/generated is taken for a damaged module by the
// wagon list.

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
console.log("typescript consumer: ok");
