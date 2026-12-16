// An application that provides Billing and calls it. scenario.sh starts it
// twice with only settings different: once with the role serve:Billing, once
// as the caller that reaches that server over the wire. The receipt's id
// carries the pid of the process whose provider answered.

import { client, provide, run } from "caravan-rpc";
import { Billing } from "./billing.caravan.js";

provide(Billing, {
  charge: ({ amountCents, currency }) => ({ amountCents, id: `${currency}-${process.pid}` }),
  async refund() {},
});

await run(async () => {
  const receipt = await client(Billing).charge({ customerId: "c1", amountCents: 250 });
  console.log(`receipt ${receipt.id}`);
});
